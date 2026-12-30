package appinstall

import (
	"cmp"
	"embed"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/validate"
)

//go:embed recipes/*.yaml
var recipeFiles embed.FS

// Recipe is a reviewed app recipe (ADR-0060).
type Recipe struct {
	ID          string   `yaml:"id" json:"id"`
	Name        string   `yaml:"name" json:"name"`
	Version     string   `yaml:"version" json:"version"`
	Description string   `yaml:"description" json:"description"`
	Homepage    string   `yaml:"homepage" json:"homepage"`
	AdminPath   string   `yaml:"admin_path" json:"admin_path,omitempty"` // where the app's admin is, under the install's address: "/wp-admin/"
	Archive     Archive  `yaml:"archive" json:"-"`
	Database    string   `yaml:"database" json:"database"` // "mysql" or ""
	Category    string   `yaml:"category" json:"category"`
	Tags        []string `yaml:"tags" json:"tags"`
	PHPMin      string   `yaml:"php_min" json:"php_min,omitempty"` // the least PHP version the app runs on, "8.1"
	PHPExt      []string `yaml:"php_ext" json:"php_ext,omitempty"` // PHP extensions the app needs and the server must have loaded, "gd"
	Inputs      []Input  `yaml:"inputs" json:"inputs"`
	Install     []Step   `yaml:"install" json:"-"`
	Update      []Step   `yaml:"update" json:"-"`
	VersionCmd  []Step   `yaml:"version_check" json:"-"`
	CanUpdate   bool     `yaml:"-" json:"can_update"`
	// Cloneable: an install may be copied to another folder (ADR-0180): its files, its database into a new one, then the clone steps, run in
	// the copy, point it at the new database and address. An app with a database needs clone steps.
	Cloneable bool   `yaml:"cloneable" json:"can_clone"`
	Clone     []Step `yaml:"clone" json:"-"`
	// Address prints the address in the app's own data and Readdress replaces {{from.url}} by {{url}} there. An app with them can
	// be pushed from a copy back to the original (ADR-0251), all but the files PushSkip names.
	Address   []Step   `yaml:"address" json:"-"`
	Readdress []Step   `yaml:"readdress" json:"-"`
	PushSkip  []string `yaml:"push_skip" json:"-"`
	// Cron is a job the app needs, made in the account's cron jobs after the install and removed with it (ADR-0187).
	Cron *Cron `yaml:"cron" json:"-"`
	// AutoInstall: a package may install the app on new accounts (ADR-0189). Every input has a default, is a secret (made at random)
	// or is the account's email, and the customer can take the app over without its password (WordPress: the WordPress manager).
	AutoInstall bool `yaml:"auto_install" json:"auto_install,omitempty"`
}

// Archive is the pinned download.
type Archive struct {
	URL    string `yaml:"url"`
	SHA256 string `yaml:"sha256"`
	Strip  int    `yaml:"strip"`
}

// Input is a value the install form asks for.
type Input struct {
	Name    string `yaml:"name" json:"name"`
	Label   string `yaml:"label" json:"label"`
	Default string `yaml:"default" json:"default,omitempty"`
	Pattern string `yaml:"pattern" json:"-"` // a regular expression, or "email"
	Secret  bool   `yaml:"secret" json:"secret"`
	Max     int    `yaml:"max" json:"max,omitempty"` // a secret's longest length, when the app takes fewer than 200 characters
	// Positional: the value is an argument that is not an option (it may not start with "-"), so a recipe may put it first in an argument.
	Positional bool `yaml:"positional" json:"-"`
	re         *regexp.Regexp
}

// Step is a command of a recipe; {{name}} fills a value into an argument.
type Step struct {
	Argv  []string   `yaml:"argv"`
	Stdin string     `yaml:"stdin"`
	Write *FileWrite `yaml:"write"` // instead of argv: a file in the install folder (ADR-0125)
}

// FileWrite is a file a step writes as the account; {{name}} fills values into the content, secrets included (it is never logged).
type FileWrite struct {
	Path    string `yaml:"path"`
	Content string `yaml:"content"`
	Mode    string `yaml:"mode"` // 0600, 0640 or 0644
}

func (w *FileWrite) mode() uint32 {
	m, err := strconv.ParseUint(w.Mode, 8, 32)
	if err != nil {
		return 0
	}
	return uint32(m)
}

var (
	recipeIDRe  = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	inputNameRe = regexp.MustCompile(`^[a-z_]{1,40}$`)
	templateRe  = regexp.MustCompile(`\{\{([a-z_.]+)\}\}`)
)

// builtins are the values XCP fills; db.password is a secret.
var builtins = map[string]bool{
	"db.name": false, "db.user": false, "db.password": true, "url": false,
	"origin": false, "urlpath": false, // the scheme and host of the site, and its folder as a path ("" or "/blog")
	"rand.a": true, "rand.b": true, // 32 random characters each, for an app's secret keys
	"from.url": false, // a clone's: the address of the install it was copied from
}

// plainBuiltins are values XCP makes that never start with "-", so a step may pass one as an argument of its own.
var plainBuiltins = map[string]bool{"db.name": true, "db.user": true, "url": true, "from.url": true}

// MinSecret is the shortest secret input.
const MinSecret = 10

func (r *Recipe) secret(name string) (known, secret bool) {
	if s, ok := builtins[name]; ok {
		return true, s
	}
	for _, in := range r.Inputs {
		if in.Name == name {
			return true, in.Secret
		}
	}
	return false, false
}

func (r *Recipe) checkSteps(what string, steps []Step) error {
	conv := make([]agent.RecipeStep, 0, len(steps))
	for i, s := range steps {
		if s.Write != nil {
			if len(s.Argv) != 0 || s.Stdin != "" {
				return fmt.Errorf("%s step %d: a step writes a file or runs a command, not both", what, i+1)
			}
			if m := templateRe.FindAllStringSubmatch(s.Write.Path, -1); len(m) > 0 {
				return fmt.Errorf("%s step %d: the path of a file is fixed text", what, i+1)
			}
			for _, m := range templateRe.FindAllStringSubmatch(s.Write.Content, -1) {
				if known, _ := r.secret(m[1]); !known {
					return fmt.Errorf("%s step %d: unknown value {{%s}}", what, i+1, m[1])
				}
			}
			conv = append(conv, agent.RecipeStep{WritePath: s.Write.Path, WriteContent: s.Write.Content, WriteMode: s.Write.mode()})
			continue
		}
		conv = append(conv, agent.RecipeStep{Argv: s.Argv, Stdin: s.Stdin})
		for j, a := range s.Argv {
			for _, m := range templateRe.FindAllStringSubmatch(a, -1) {
				known, secret := r.secret(m[1])
				switch {
				case !known:
					return fmt.Errorf("%s step %d: unknown value {{%s}}", what, i+1, m[1])
				case secret:
					return fmt.Errorf("%s step %d: the secret {{%s}} must go to stdin, not the command line", what, i+1, m[1])
				case j == 0 || (strings.HasPrefix(a, "{{") && !r.positional(m[1])):
					return fmt.Errorf("%s step %d: argument %q must start with fixed text", what, i+1, a)
				}
			}
		}
		for _, m := range templateRe.FindAllStringSubmatch(s.Stdin, -1) {
			if known, _ := r.secret(m[1]); !known {
				return fmt.Errorf("%s step %d: unknown value {{%s}}", what, i+1, m[1])
			}
		}
	}
	if err := agent.CheckRecipeSteps(conv); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func (r *Recipe) check() error {
	if !recipeIDRe.MatchString(r.ID) || r.Name == "" || r.Version == "" {
		return fmt.Errorf("recipe %q: id, name and version are required", r.ID)
	}
	if err := agent.CheckRecipeArchive(agent.RecipeArchive{URL: r.Archive.URL, SHA256: r.Archive.SHA256, Strip: r.Archive.Strip}); err != nil {
		return fmt.Errorf("recipe %s: %w", r.ID, err)
	}
	if r.Database != "" && r.Database != "mysql" {
		return fmt.Errorf("recipe %s: database is mysql or empty", r.ID)
	}
	if r.PHPMin != "" && !versionRe.MatchString(r.PHPMin) {
		return fmt.Errorf("recipe %s: php_min is like 8.1", r.ID)
	}
	if len(r.PHPExt) > 10 {
		return fmt.Errorf("recipe %s: at most 10 php_ext", r.ID)
	}
	for _, e := range r.PHPExt {
		if !phpExtRe.MatchString(e) {
			return fmt.Errorf("recipe %s: php_ext %q", r.ID, e)
		}
	}
	if r.AdminPath != "" && !adminPathRe.MatchString(r.AdminPath) {
		return fmt.Errorf("recipe %s: admin_path is a path like /wp-admin/", r.ID)
	}
	if r.Category == "" || len(r.Category) > 40 || len(r.Tags) > 8 {
		return fmt.Errorf("recipe %s: a category, and at most 8 tags", r.ID)
	}
	seen := map[string]bool{}
	for i := range r.Inputs {
		in := &r.Inputs[i]
		if !inputNameRe.MatchString(in.Name) || seen[in.Name] || strings.HasPrefix(in.Name, "db") || in.Name == "url" {
			return fmt.Errorf("recipe %s: input name %q", r.ID, in.Name)
		}
		seen[in.Name] = true
		if in.Max != 0 && (!in.Secret || in.Max < MinSecret || in.Max > 200) {
			return fmt.Errorf("recipe %s: input %s: max is for secrets, %d to 200", r.ID, in.Name, MinSecret)
		}
		if !in.Secret && in.Pattern != "email" {
			re, err := regexp.Compile(in.Pattern)
			if err != nil || in.Pattern == "" || !strings.HasPrefix(in.Pattern, "^") || !strings.HasSuffix(in.Pattern, "$") {
				return fmt.Errorf("recipe %s: input %s needs an anchored pattern", r.ID, in.Name)
			}
			in.re = re
		}
	}
	if len(r.Install) == 0 {
		return fmt.Errorf("recipe %s: no install steps", r.ID)
	}
	if len(r.Clone) > 0 && !r.Cloneable || r.Cloneable && r.Database != "" && len(r.Clone) == 0 {
		return fmt.Errorf("recipe %s: clone steps go with cloneable, and an app with a database needs them", r.ID)
	}
	for what, steps := range map[string][]Step{"install": r.Install, "update": r.Update, "version": r.VersionCmd, "clone": r.Clone, "address": r.Address, "readdress": r.Readdress} {
		if err := r.checkSteps(what, steps); err != nil {
			return fmt.Errorf("recipe %s: %w", r.ID, err)
		}
	}
	if r.AutoInstall && slices.ContainsFunc(r.Inputs, func(in Input) bool { return in.Default == "" && !in.Secret && in.Pattern != "email" }) {
		return fmt.Errorf("recipe %s: auto_install needs a default for every input that is not a secret or the email", r.ID)
	}
	if r.Cron != nil {
		if r.Cloneable { // shortcut: a copy gets no cron job of its own yet; add one to cloneJob when a cloneable app needs it
			return fmt.Errorf("recipe %s: an app with a cron job is not cloneable yet", r.ID)
		}
		if _, err := validate.CronSchedule(r.Cron.Schedule); err != nil {
			return fmt.Errorf("recipe %s: cron schedule: %w", r.ID, err)
		}
		if len(r.Cron.Argv) == 0 || len(r.Cron.Argv) > 8 || r.Cron.Argv[0] != "php" ||
			slices.ContainsFunc(r.Cron.Argv, func(a string) bool { return !cronArgRe.MatchString(a) }) {
			return fmt.Errorf("recipe %s: cron argv: php and up to 7 plain arguments", r.ID)
		}
	}
	if len(r.Address) > 1 || (len(r.Address) == 0) != (len(r.Readdress) == 0) || len(r.Address) > 0 && (!r.Cloneable || r.Database == "") {
		return fmt.Errorf("recipe %s: one address step goes with readdress, in a cloneable app with a database", r.ID)
	}
	if slices.ContainsFunc(r.PushSkip, func(f string) bool { return f == "" || strings.Contains(f, "/") }) {
		return fmt.Errorf("recipe %s: push_skip names files directly in the app's folder", r.ID)
	}
	if len(r.VersionCmd) > 1 {
		return fmt.Errorf("recipe %s: one version step", r.ID)
	}
	r.CanUpdate = len(r.Update) > 0
	return nil
}

// DropInDir is where an admin adds recipes of their own: one <id>.yaml
// each, checked like the built-in ones.
const DropInDir = "/etc/xcp/recipes.d"

var adminPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/?=&:-]{0,100}$`)

func parseRecipe(name string, b []byte) (*Recipe, error) {
	var r Recipe
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := r.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if strings.TrimSuffix(name, ".yaml") != r.ID {
		return nil, fmt.Errorf("%s: the file must be named after the id %s", name, r.ID)
	}
	return &r, nil
}

// LoadRecipes reads and checks the embedded recipes, by name.
func LoadRecipes() ([]*Recipe, error) {
	ents, err := recipeFiles.ReadDir("recipes")
	if err != nil {
		return nil, err
	}
	var out []*Recipe
	for _, e := range ents {
		b, err := recipeFiles.ReadFile("recipes/" + e.Name())
		if err != nil {
			return nil, err
		}
		r, err := parseRecipe(e.Name(), b)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// AddDropIns adds the recipes found in dir to rs. A bad file or an id
// already taken is skipped and reported, so one typo cannot stop the panel.
func AddDropIns(rs []*Recipe, dir string) ([]*Recipe, []error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return rs, nil // no folder, no extra recipes
	}
	var bad []error
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		var r *Recipe
		if err == nil {
			r, err = parseRecipe(e.Name(), b)
		}
		if err == nil && slices.ContainsFunc(rs, func(x *Recipe) bool { return x.ID == r.ID }) {
			err = fmt.Errorf("%s: id %s is already in the catalogue", e.Name(), r.ID)
		}
		if err != nil {
			bad = append(bad, err)
			continue
		}
		rs = append(rs, r)
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	return rs, bad
}

// checkInputs validates what the form sent, filling defaults; it returns
// the field at fault.
func (r *Recipe) checkInputs(in map[string]string) (map[string]string, string, error) {
	out := map[string]string{}
	for _, i := range r.Inputs {
		v, ok := in[i.Name]
		if !ok || v == "" {
			v = i.Default
		}
		switch {
		case i.Positional && strings.HasPrefix(v, "-"):
			return nil, i.Name, fmt.Errorf("%s: may not start with a dash", i.Label)
		case i.Secret:
			if longest := cmp.Or(i.Max, 200); len(v) < MinSecret || len(v) > longest || strings.ContainsAny(v, "\x00\r\n") {
				return nil, i.Name, fmt.Errorf("%s: %d to %d characters on one line", i.Label, MinSecret, longest)
			}
		case i.Pattern == "email":
			// Recipes put an address inside PHP strings: no character PHP reads there ($ { } \ ' " `), though email allows some of them.
			if a, err := mail.ParseAddress(v); err != nil || a.Address != v || len(v) > 200 || strings.ContainsAny(v, "${}\\'\"`") {
				return nil, i.Name, fmt.Errorf("%s: an email address", i.Label)
			}
		case !i.re.MatchString(v):
			return nil, i.Name, fmt.Errorf("%s: not in the expected form", i.Label)
		}
		out[i.Name] = v
	}
	for k := range in {
		if !slices.ContainsFunc(r.Inputs, func(i Input) bool { return i.Name == k }) {
			return nil, k, fmt.Errorf("%s is not asked by this recipe", k)
		}
	}
	return out, "", nil
}

// fill puts the values into steps.
func fill(steps []Step, values map[string]string) []agent.RecipeStep {
	sub := func(s string) string {
		return templateRe.ReplaceAllStringFunc(s, func(m string) string { return values[templateRe.FindStringSubmatch(m)[1]] })
	}
	out := make([]agent.RecipeStep, 0, len(steps))
	for _, s := range steps {
		if s.Write != nil {
			out = append(out, agent.RecipeStep{WritePath: s.Write.Path, WriteContent: sub(s.Write.Content), WriteMode: s.Write.mode()})
			continue
		}
		argv := make([]string, len(s.Argv))
		for i, a := range s.Argv {
			argv[i] = sub(a)
		}
		out = append(out, agent.RecipeStep{Argv: argv, Stdin: sub(s.Stdin)})
	}
	return out
}

var (
	versionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	phpExtRe  = regexp.MustCompile(`^[a-z][a-z0-9_]{1,24}$`)
	cronArgRe = regexp.MustCompile(`^[A-Za-z0-9_./:=-]{1,100}$`) // nothing the shell reads
)

// phpAtLeast tells whether PHP version have ("8.3") is at least want ("8.1"). An empty have (the server's default) is taken to be enough.
func phpAtLeast(have, want string) bool {
	if have == "" || want == "" {
		return true
	}
	var h1, h2, w1, w2 int
	if _, err := fmt.Sscanf(have, "%d.%d", &h1, &h2); err != nil {
		return true
	}
	if _, err := fmt.Sscanf(want, "%d.%d", &w1, &w2); err != nil {
		return true
	}
	return h1 > w1 || (h1 == w1 && h2 >= w2)
}

// older tells whether version have comes before want, comparing dot-separated numbers ("6.9" before "6.10"); an app that updated
// itself past the recipe, or a version that is not numbers, is not older.
func older(have, want string) bool {
	h, w := strings.Split(have, "."), strings.Split(want, ".")
	for i := range max(len(h), len(w)) {
		var a, b int
		var err error
		if i < len(h) {
			if a, err = strconv.Atoi(h[i]); err != nil {
				return false
			}
		}
		if i < len(w) {
			if b, err = strconv.Atoi(w[i]); err != nil {
				return false
			}
		}
		if a != b {
			return a < b
		}
	}
	return false
}

// positional tells whether an input is declared to be a positional argument.
func (r *Recipe) positional(name string) bool {
	if plainBuiltins[name] {
		return true
	}
	for _, in := range r.Inputs {
		if in.Name == name {
			return in.Positional
		}
	}
	return false
}

// Cron is a recipe's cron job: when it runs, and the command, run in the app's folder.
type Cron struct {
	Schedule string   `yaml:"schedule"`
	Argv     []string `yaml:"argv"`
}

// command is the job's shell line for an install in folder (relative to the home, where cron jobs start).
func (c *Cron) command(folder string) string {
	return "cd '" + strings.ReplaceAll(folder, "'", `'\''`) + "' && " + strings.Join(c.Argv, " ")
}

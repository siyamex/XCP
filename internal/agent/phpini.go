package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// phpIniRule checks the value of one php.ini setting a domain may change
// (USR-WEB-02). Only these keys are taken: the security settings of the
// pool (open_basedir, upload limits, temp folders) stay the server's.
type phpIniRule struct {
	re       *regexp.Regexp
	min, max int64 // for whole numbers; both 0: not a number
}

var (
	onOff  = regexp.MustCompile(`^(On|Off)$`)
	number = regexp.MustCompile(`^-?[0-9]{1,7}$`)
)

var phpIniRules = map[string]phpIniRule{
	"memory_limit":           {re: regexp.MustCompile(`^[0-9]{1,4}M$`)},
	"max_execution_time":     {re: number, min: 1, max: 3600},
	"max_input_time":         {re: number, min: -1, max: 3600},
	"max_input_vars":         {re: number, min: 100, max: 100000},
	"display_errors":         {re: onOff},
	"log_errors":             {re: onOff},
	"error_reporting":        {re: regexp.MustCompile(`^E_[A-Z_]+( *[&|^] *~? *E_[A-Z_]+){0,6}$`)},
	"date.timezone":          {re: regexp.MustCompile(`^[A-Za-z]+(/[A-Za-z0-9_+-]+){0,2}$`)},
	"session.gc_maxlifetime": {re: number, min: 60, max: 2592000},
	"short_open_tag":         {re: onOff},
	"output_buffering":       {re: regexp.MustCompile(`^(On|Off|[0-9]{1,7})$`)},
	"allow_url_fopen":        {re: onOff},
	"default_socket_timeout": {re: number, min: 1, max: 600},
}

// globalIniRules are the php.ini settings the admin sets for a whole PHP
// version (ADM-WEB-05): the domains' and more. The pools' own settings
// (open_basedir, temp folders, upload sizes) stay the pools'; a domain's
// values override these.
var globalIniRules = func() map[string]phpIniRule {
	m := map[string]phpIniRule{
		"max_file_uploads":                {re: number, min: 1, max: 1000},
		"disable_functions":               {re: regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*( *, *[A-Za-z_][A-Za-z0-9_]*){0,199}$`)},
		"expose_php":                      {re: onOff},
		"realpath_cache_size":             {re: regexp.MustCompile(`^[0-9]{1,5}[KM]$`)},
		"session.cookie_httponly":         {re: onOff},
		"session.cookie_secure":           {re: onOff},
		"session.use_strict_mode":         {re: onOff},
		"mail.add_x_header":               {re: onOff},
		"zend.assertions":                 {re: regexp.MustCompile(`^(-1|0|1)$`)},
		"opcache.enable":                  {re: onOff},
		"opcache.memory_consumption":      {re: number, min: 16, max: 4096},
		"opcache.interned_strings_buffer": {re: number, min: 1, max: 256},
		"opcache.max_accelerated_files":   {re: number, min: 200, max: 1000000},
		"opcache.validate_timestamps":     {re: onOff},
		"opcache.revalidate_freq":         {re: number, min: 0, max: 86400},
		"opcache.jit_buffer_size":         {re: regexp.MustCompile(`^[0-9]{1,4}M$`)},
	}
	for k, r := range phpIniRules {
		m[k] = r
	}
	return m
}()

// GlobalPHPIniKeys returns the settings the admin may set per PHP version, sorted.
func GlobalPHPIniKeys() []string {
	keys := make([]string, 0, len(globalIniRules))
	for k := range globalIniRules {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// CheckGlobalPHPIni validates a PHP version's settings. The panel uses it too.
func CheckGlobalPHPIni(ini map[string]string) error {
	if len(ini) > len(globalIniRules) {
		return invalid("too many php.ini settings")
	}
	for k, v := range ini {
		r, ok := globalIniRules[k]
		if !ok {
			return invalid("php.ini setting %q cannot be changed here", k)
		}
		if err := checkIniValue(k, v, r); err != nil {
			return err
		}
	}
	return nil
}

func checkIniValue(k, v string, r phpIniRule) error {
	if !r.re.MatchString(v) {
		return invalid("php.ini %s: %q is not a value it takes", k, v)
	}
	if r.min != 0 || r.max != 0 {
		n, _ := strconv.ParseInt(v, 10, 64)
		if n < r.min || n > r.max {
			return invalid("php.ini %s must be %d to %d", k, r.min, r.max)
		}
	}
	if k == "memory_limit" {
		if n, _ := strconv.Atoi(strings.TrimSuffix(v, "M")); n < 16 || n > MaxMemoryMB {
			return invalid("php.ini memory_limit must be 16M to %dM", MaxMemoryMB)
		}
	}
	return nil
}

// globalIniFile is the file of a PHP version's settings in its conf.d.
const globalIniFile = "99-xcp.ini"

const globalIniHeader = "; Managed by XCP (server PHP settings). Do not edit: changes are overwritten.\n"

func renderGlobalIni(ini map[string]string) []byte {
	var b strings.Builder
	b.WriteString(globalIniHeader)
	for _, kv := range sortedIni(ini) {
		fmt.Fprintf(&b, "%s = %s\n", kv[0], kv[1])
	}
	return []byte(b.String())
}

// parseGlobalIni reads back what renderGlobalIni wrote; unknown lines are ignored.
func parseGlobalIni(b []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(strings.TrimSpace(line), ";") {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if _, known := globalIniRules[k]; known {
			out[k] = v
		}
	}
	return out
}

// MaxMemoryMB bounds memory_limit.
const MaxMemoryMB = 2048

// PHPIniKeys returns the php.ini settings a domain may change, sorted.
func PHPIniKeys() []string {
	keys := make([]string, 0, len(phpIniRules))
	for k := range phpIniRules {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// CheckPHPIni validates a domain's php.ini values. The panel uses it too.
func CheckPHPIni(ini map[string]string) error {
	for k, v := range ini {
		r, ok := phpIniRules[k]
		if !ok {
			return invalid("php.ini setting %q cannot be changed here", k)
		}
		if err := checkIniValue(k, v, r); err != nil {
			return err
		}
	}
	return nil
}

// phpPool is one PHP-FPM pool of a site: the site's own, or one for the
// domains that chose another version or their own php.ini values.
type phpPool struct {
	Name, Socket string
	Version      string
	Ini          [][2]string // sorted
}

// poolKey names a pool after its version and values, so a domain keeps its
// pool (and socket) as long as they stay the same.
func poolKey(version string, ini map[string]string) string {
	keys := make([]string, 0, len(ini))
	for k := range ini {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	fmt.Fprint(h, version)
	for _, k := range keys {
		fmt.Fprintf(h, "\x00%s=%s", k, ini[k])
	}
	return hex.EncodeToString(h.Sum(nil))[:8]
}

func sortedIni(ini map[string]string) [][2]string {
	out := make([][2]string, 0, len(ini))
	for k, v := range ini {
		out = append(out, [2]string{k, v})
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
	return out
}

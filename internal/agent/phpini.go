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

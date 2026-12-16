package httpapi

import (
	"bufio"
	"os"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const baselineFile = "../../api/v1-baseline.txt"

// apiSurface lists what API v1 promises, one line per operation: the method, the path, the operationId and the success status codes.
// Adding an operation or a status code is allowed; removing or renaming one is a break (docs/api-compatibility.md).
func apiSurface(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]yaml.Node `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	var out []string
	for path, item := range spec.Paths {
		for method, node := range item {
			switch method {
			case "get", "put", "post", "delete", "patch":
			default:
				continue
			}
			var op struct {
				OperationID string               `yaml:"operationId"`
				Responses   map[string]yaml.Node `yaml:"responses"`
			}
			if err := node.Decode(&op); err != nil {
				t.Fatal(err)
			}
			var ok []string
			for code := range op.Responses {
				if strings.HasPrefix(code, "2") {
					ok = append(ok, code)
				}
			}
			sort.Strings(ok)
			if len(ok) == 0 {
				ok = []string{"-"} // an upgrade or a redirect: no 2xx code
			}
			out = append(out, strings.ToUpper(method)+" "+path+" "+op.OperationID+" "+strings.Join(ok, ","))
		}
	}
	sort.Strings(out)
	return out
}

// TestAPIv1StaysCompatible fails when an operation that API v1 had is gone, renamed or answers with fewer success codes. New operations are fine; record
// them in the baseline with XCP_UPDATE_API_BASELINE=1 go test ./internal/httpapi -run TestAPIv1StaysCompatible (it only ever adds lines).
func TestAPIv1StaysCompatible(t *testing.T) {
	now := apiSurface(t)
	have := map[string]bool{}
	for _, l := range now {
		have[l] = true
	}
	var base []string
	if f, err := os.Open(baselineFile); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if l := strings.TrimSpace(sc.Text()); l != "" && !strings.HasPrefix(l, "#") {
				base = append(base, l)
			}
		}
		f.Close()
	} else if os.Getenv("XCP_UPDATE_API_BASELINE") == "" {
		t.Fatal(err)
	}
	if os.Getenv("XCP_UPDATE_API_BASELINE") != "" {
		merged := map[string]bool{}
		for _, l := range base {
			merged[l] = true
		}
		for _, l := range now {
			merged[l] = true
		}
		var all []string
		for l := range merged {
			all = append(all, l)
		}
		sort.Strings(all)
		head := "# The operations API v1 promises: METHOD path operationId success-codes. Removing or renaming one is a breaking change (docs/api-compatibility.md).\n"
		if err := os.WriteFile(baselineFile, []byte(head+strings.Join(all, "\n")+"\n"), 0o644); err != nil { //nolint:gosec // a repository file
			t.Fatal(err)
		}
		return
	}
	for _, l := range base {
		if have[l] {
			continue
		}
		// A line is also fine when the same operation only gained success codes.
		parts := strings.SplitN(l, " ", 4)
		kept := false
		for _, n := range now {
			np := strings.SplitN(n, " ", 4)
			if len(np) == 4 && len(parts) == 4 && np[0] == parts[0] && np[1] == parts[1] && np[2] == parts[2] {
				kept = true
				for _, c := range strings.Split(parts[3], ",") {
					if c != "" && !strings.Contains(","+np[3]+",", ","+c+",") {
						kept = false
					}
				}
			}
		}
		if !kept {
			t.Errorf("API v1 promised %q and the spec no longer has it", l)
		}
	}
}

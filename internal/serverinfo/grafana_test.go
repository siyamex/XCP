package serverinfo

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"testing"
)

// The Grafana dashboard (docs/grafana/xcp-dashboard.json) may use only
// metrics the exporter emits, and must import with any Prometheus.
func TestGrafanaDashboardUsesOurMetrics(t *testing.T) {
	b, err := os.ReadFile("../../docs/grafana/xcp-dashboard.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Inputs []struct{ Name, Type string } `json:"__inputs"`
		Panels []struct {
			ID         int    `json:"id"`
			Title      string `json:"title"`
			Datasource struct {
				UID string `json:"uid"`
			} `json:"datasource"`
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Inputs) != 1 || d.Inputs[0].Name != "DS_PROMETHEUS" || d.Inputs[0].Type != "datasource" {
		t.Errorf("inputs: %+v", d.Inputs)
	}
	name := regexp.MustCompile(`\bxcp_[a-z0-9_]+`)
	ids, used := map[int]bool{}, map[string]bool{}
	for _, p := range d.Panels {
		if ids[p.ID] {
			t.Errorf("panel id %d twice", p.ID)
		}
		ids[p.ID] = true
		if p.Datasource.UID != "${DS_PROMETHEUS}" {
			t.Errorf("panel %q: datasource %q", p.Title, p.Datasource.UID)
		}
		if len(p.Targets) == 0 {
			t.Errorf("panel %q has no query", p.Title)
		}
		for _, tg := range p.Targets {
			for _, m := range name.FindAllString(tg.Expr, -1) {
				used[m] = true
				if !slices.Contains(MetricFamilies, m) {
					t.Errorf("panel %q uses %s, which the exporter does not emit", p.Title, m)
				}
			}
		}
	}
	if len(used) < 10 {
		t.Errorf("the dashboard uses only %d metrics", len(used))
	}
}

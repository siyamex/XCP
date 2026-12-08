package install

import (
	"slices"
	"testing"
)

func TestProfiles(t *testing.T) {
	want := map[string][]string{
		"minimal": nil,
		"web":     {"web", "db", "ftp"},
		"mail":    {"mail"},
		"dns":     {"dns"},
		"full":    {"web", "db", "ftp", "mail", "dns"},
	}
	if len(Profiles) != len(want) {
		t.Fatalf("%d profiles", len(Profiles))
	}
	for name, roles := range want {
		p, err := ProfileByName(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if got := p.Roles(); !slices.Equal(got, roles) {
			t.Errorf("%s: roles %v, want %v", name, got, roles)
		}
		var o Options
		p.Apply(&o)
		if o.NoWeb != !slices.Contains(roles, "web") || o.NoDNS != !slices.Contains(roles, "dns") ||
			o.NoDB != !slices.Contains(roles, "db") || o.NoMail != !slices.Contains(roles, "mail") || o.NoFTP != !slices.Contains(roles, "ftp") {
			t.Errorf("%s: options %+v", name, o)
		}
		if p.Summary == "" {
			t.Errorf("%s has no summary", name)
		}
	}
	if p, err := ProfileByName("FULL"); err != nil || p.Name != "full" {
		t.Errorf("case: %v %v", p, err)
	}
	if _, err := ProfileByName("everything"); err == nil {
		t.Error("an unknown profile was accepted")
	}
}

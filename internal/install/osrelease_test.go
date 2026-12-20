package install

import (
	"slices"
	"testing"
)

func TestRHELFamilyAndRoles(t *testing.T) {
	for osr, want := range map[string]bool{
		"ID=almalinux\nVERSION_ID=\"9.4\"\n": true, "ID=\"rocky\"\nVERSION_ID=\"9.5\"\n": true,
		"ID=almalinux\nVERSION_ID=\"8.10\"\n": false, "ID=ubuntu\nVERSION_ID=\"24.04\"\n": false, "": false,
	} {
		if RHELFamily(osr) != want {
			t.Errorf("%q: want %v", osr, want)
		}
	}
	if m := RHELMissing(Options{}); !slices.Equal(m, []string{"--no-mail", "--no-dns", "--no-ftp"}) {
		t.Errorf("a full install: %v", m)
	}
	if m := RHELMissing(Options{NoMail: true, NoFTP: true, Node: true}); len(m) != 0 {
		t.Errorf("a node needs no --no-dns: %v", m)
	}
	if m := RHELMissing(Options{NoMail: true, NoDNS: true, NoFTP: true}); len(m) != 0 {
		t.Errorf("web and databases only: %v", m)
	}
}

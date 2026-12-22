package osinfo

import "testing"

func TestRHELFamily(t *testing.T) {
	for osr, want := range map[string]bool{
		"ID=almalinux\nVERSION_ID=\"9.4\"\n": true, "ID=\"rocky\"\nVERSION_ID=\"9.5\"\n": true,
		"ID=almalinux\nVERSION_ID=\"8.10\"\n": false, "ID=ubuntu\nVERSION_ID=\"24.04\"\n": false, "": false,
	} {
		if RHELFamily(osr) != want {
			t.Errorf("%q: want %v", osr, want)
		}
	}
}

func TestDovecot24(t *testing.T) {
	for osr, want := range map[string]bool{
		"ID=debian\nVERSION_ID=\"13\"\n": true, "ID=debian\nVERSION_ID=\"12\"\n": false, "ID=ubuntu\nVERSION_ID=\"24.04\"\n": false, "": false,
	} {
		if Dovecot24(osr) != want {
			t.Errorf("%q: want %v", osr, want)
		}
	}
}

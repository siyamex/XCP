package main

import "testing"

func TestSupportedOS(t *testing.T) {
	for osRelease, want := range map[string]bool{
		"ID=ubuntu\nVERSION_ID=\"24.04\"\n":                                              true,
		"PRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nID=debian\nVERSION_ID=\"12\"\n": true,
		"ID=ubuntu\nVERSION_ID=\"22.04\"\n":                                              false,
		"ID=debian\nVERSION_ID=\"13\"\n":                                                 true,
		"ID=debian\nVERSION_ID=\"11\"\n":                                                 false,
		"ID=almalinux\nVERSION_ID=\"9.4\"\n":                                             true,
		"ID=\"rocky\"\nVERSION_ID=\"9.5\"\n":                                             true,
		"ID=almalinux\nVERSION_ID=\"8.10\"\n":                                            false,
		"":                                                                               false,
	} {
		if got := supportedOS(osRelease); got != want {
			t.Errorf("%q: %v, want %v", osRelease, got, want)
		}
	}
}

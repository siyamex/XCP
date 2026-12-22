// Package osinfo tells which family of Linux this is, for the few places the installer and the agent differ between Debian-like systems and the RHEL
// family (ADR-0167, ADR-0168), and between Dovecot 2.3 and 2.4 (ADR-0169).
package osinfo

import (
	"os"
	"strings"
	"sync"
)

// RHELFamily tells whether an os-release text names a RHEL-family system XCP installs on: AlmaLinux 9, Rocky Linux 9.
func RHELFamily(osRelease string) bool {
	id, ver := Field(osRelease, "ID"), Field(osRelease, "VERSION_ID")
	return (id == "almalinux" || id == "rocky") && strings.HasPrefix(ver, "9")
}

// Field returns a key of an os-release text, unquoted.
func Field(osRelease, key string) string {
	for _, line := range strings.Split(osRelease, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

// Dovecot24 tells whether an os-release text names a system whose Dovecot is 2.4, with its new configuration: Debian 13.
func Dovecot24(osRelease string) bool {
	return Field(osRelease, "ID") == "debian" && Field(osRelease, "VERSION_ID") == "13"
}

// here applies f to this machine's /etc/os-release, read once.
func here(f func(string) bool) func() bool {
	return sync.OnceValue(func() bool {
		b, err := os.ReadFile("/etc/os-release")
		return err == nil && f(string(b))
	})
}

var (
	// RHEL tells whether this machine is of the RHEL family.
	RHEL = here(RHELFamily)
	// NewDovecot tells whether this machine's Dovecot is 2.4.
	NewDovecot = here(Dovecot24)
)

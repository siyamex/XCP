package install

import "strings"

// RHELFamily tells whether /etc/os-release names a system of the RHEL family XCP installs on, stage 1 (ADR-0167): AlmaLinux 9, Rocky Linux 9.
func RHELFamily(osRelease string) bool {
	id, ver := osReleaseField(osRelease, "ID"), osReleaseField(osRelease, "VERSION_ID")
	return (id == "almalinux" || id == "rocky") && strings.HasPrefix(ver, "9")
}

func osReleaseField(osRelease, key string) string {
	for _, line := range strings.Split(osRelease, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

// RHELMissing names the roles that must be left out on the RHEL family in stage 1 (ADR-0167) but were asked for: mail, DNS (a node has none) and FTP.
func RHELMissing(o Options) []string {
	var out []string
	if !o.NoMail {
		out = append(out, "--no-mail")
	}
	if !o.NoDNS && !o.Node {
		out = append(out, "--no-dns")
	}
	if !o.NoFTP {
		out = append(out, "--no-ftp")
	}
	return out
}

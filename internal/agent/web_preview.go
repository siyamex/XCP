package agent

import "regexp"

// previewRe is a host name of at least two labels, as the panel makes them.
var previewRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// previewName returns a temporary host name if it is one; anything else is
// dropped, so a bad value cannot put text into the virtual host.
func previewName(s string) string {
	if len(s) > 253 || !previewRe.MatchString(s) {
		return ""
	}
	return s
}

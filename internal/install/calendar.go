package install

import (
	"crypto/rand"
	"encoding/hex"
)

// Calendars and contacts (USR-MAIL-13, ADR-0111): Radicale serves CalDAV and CardDAV on 127.0.0.1 only. It accepts one
// secret instead of passwords, which only the panel knows: the panel signs the mailbox's owner in and passes the
// request on as that mailbox, so nobody on the server can reach a calendar by talking to Radicale's port.
const (
	RadicaleConf       = "/etc/radicale/config"
	RadicaleSecret     = "/etc/radicale/xcp-secret" //nolint:gosec // G101: a file path, not a credential
	RadicaleAuthDir    = "/usr/local/lib/xcp"
	RadicaleAuthModule = RadicaleAuthDir + "/xcp_radicale_auth.py"
	RadicaleDropIn     = "/etc/systemd/system/radicale.service.d/xcp.conf"
	RadicalePort       = "5232"
	RadicaleData       = "/var/lib/radicale/collections"
)

const radicaleConf = `# Managed by XCP (xcp-install); changes are overwritten.
[server]
hosts = 127.0.0.1:` + RadicalePort + `
max_connections = 40
max_content_length = 50000000
timeout = 60

[auth]
type = xcp_radicale_auth

[rights]
type = owner_only

[storage]
filesystem_folder = /var/lib/radicale/collections

[web]
type = none

[logging]
level = warning
`

// radicaleAuth is Radicale's sign-in module: any user name, one secret, read from the file the panel also reads.
const radicaleAuth = `# Managed by XCP (xcp-install). Radicale asks this module who a request is from.
import hmac

from radicale.auth import BaseAuth


class Auth(BaseAuth):
    def _login(self, login, password):
        try:
            with open("` + RadicaleSecret + `", "rb") as f:
                secret = f.read().strip()
        except OSError:
            return ""
        if secret and hmac.compare_digest(password.encode(), secret):
            return login
        return ""

    if not hasattr(BaseAuth, "_login"):  # Radicale before 3.2 calls login() itself
        login = _login
`

const radicaleDropIn = `# Managed by XCP (xcp-install).
[Service]
Environment=PYTHONPATH=` + RadicaleAuthDir + `
`

// newSecret is a random value for a secret file.
func newSecret() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return []byte(hex.EncodeToString(b) + "\n"), nil
}

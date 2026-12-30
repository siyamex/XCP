package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"

	"github.com/siyamex/XCP/internal/agent"
)

// AdminerDir holds Adminer, the web tool for PostgreSQL databases (ADR-0257). Apache serves only its public/ folder: adminer.php by itself
// would let anyone sign in to any database server from here.
const AdminerDir = "/usr/share/xcp/adminer"

// adminerRelease is pinned like phpMyAdmin; it is one PHP file. Tests swap it.
var adminerRelease = release{
	Name:    "Adminer",
	Version: "6.3.4",
	URL:     "https://github.com/vrana/adminer/releases/download/v6.3.4/adminer-6.3.4-en.php",
	SHA256:  "8893dc5c58e0528bf9f580d311f3f1bdc1765b0614b54af77871daff93b7530e",
}

// adminerIndex signs in with a one-time ticket from the agent and runs Adminer on this server's PostgreSQL alone, as the ticket's role.
const adminerIndex = `<?php
// Managed by XCP (xcp-install); changes are overwritten. ADR-0257.
declare(strict_types=1);

function xcp_page(int $code, string $message): never
{
    http_response_code($code);
    header('Content-Type: text/html; charset=utf-8');
    header('Cache-Control: no-store');
    echo '<!doctype html><meta charset="utf-8"><title>PostgreSQL</title><p>', htmlspecialchars($message), "</p>\n";
    exit;
}

header('Referrer-Policy: same-origin');
session_set_cookie_params(['lifetime' => 0, 'path' => '/adminer/', 'secure' => true, 'httponly' => true, 'samesite' => 'Lax']);
session_name('adminer_sid'); // Adminer's own name for it
session_start();

$ticket = $_GET['ticket'] ?? null;
if ($ticket !== null) {
    if (!is_string($ticket) || preg_match('/^[0-9a-f]{64}$/', $ticket) !== 1) {
        xcp_page(400, 'Open Adminer from your control panel.');
    }
    // Claim the ticket first, so it works once even if two requests race.
    $path = '` + agent.PMATicketDir + `/' . $ticket;
    $claimed = $path . '.used-' . bin2hex(random_bytes(8));
    if (!@rename($path, $claimed)) {
        xcp_page(403, 'This sign-in link was used already or has expired. Open Adminer from your control panel again.');
    }
    $raw = @file_get_contents($claimed);
    @unlink($claimed);
    $t = is_string($raw) ? json_decode($raw, true) : null;
    if (!is_array($t) || !is_string($t['user'] ?? null) || !is_string($t['password'] ?? null) || !is_array($t['databases'] ?? null)
        || $t['databases'] === [] || (int) ($t['expires'] ?? 0) < time()) {
        xcp_page(403, 'This sign-in link has expired. Open Adminer from your control panel again.');
    }
    session_regenerate_id(true);
    $_SESSION = ['xcp' => ['user' => $t['user'], 'databases' => $t['databases']], 'pwds' => ['pgsql' => ['' => [$t['user'] => $t['password']]]]];
}
$xcp = $_SESSION['xcp'] ?? null;
if (!is_array($xcp) || !isset($_SESSION['pwds']['pgsql'][''][$xcp['user']])) {
    xcp_page(200, 'Open Adminer from your control panel.');
}
// Only this server's PostgreSQL, as the role of the ticket: no other kind of server, address or name.
unset($_POST['auth']);
foreach (['server', 'sqlite', 'sqlite2', 'mssql', 'oracle'] as $other) {
    if (isset($_GET[$other])) {
        xcp_page(400, 'Only your PostgreSQL databases open here.');
    }
}
if (!isset($_GET['file']) && (($_GET['pgsql'] ?? null) !== '' || ($_GET['username'] ?? null) !== $xcp['user'])) {
    header('Cache-Control: no-store');
    header('Location: /adminer/?' . http_build_query(['pgsql' => '', 'username' => $xcp['user'], 'db' => $xcp['databases'][0]]));
    exit;
}

session_write_close(); // Adminer opens it again

// The released file has no parameter types, so these have none.
function adminer_object()
{
    class XcpAdminer extends \Adminer\Adminer
    {
        public function name(): string { return 'PostgreSQL'; }
        public function credentials(): array { return ['', $_SESSION['xcp']['user'], \Adminer\get_password()]; }
        public function login($login, #[\SensitiveParameter] $password) { return $login === $_SESSION['xcp']['user']; }
        public function databases($flush = true): array { return $_SESSION['xcp']['databases']; }
        public function loginForm(): void { echo '<p>Open Adminer from your control panel again.</p>'; }
        public function permanentLogin($create = false): string { return ''; }
        public function verifyVersion(): bool { return false; }
        public function donation(): string { return ''; }
        public function serviceWorker(): void {}
        public function manifest(): array { return []; }
    }
    return new XcpAdminer();
}

require '` + AdminerDir + `/adminer.php';
`

// adminer installs the pinned file and the page that signs in to it; it runs in phpMyAdmin's PHP pool, as the same user.
func (in *installer) adminer(ctx context.Context) error {
	if err := in.makeDirs([]dirSpec{{AdminerDir, 0o755, rootRoot}, {AdminerDir + "/public", 0o755, rootRoot}}); err != nil {
		return err
	}
	file := path.Join(AdminerDir, "adminer.php")
	hash := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	if b, err := os.ReadFile(in.path(file)); err != nil || hash(b) != adminerRelease.SHA256 {
		in.logf("    downloading %s %s", adminerRelease.Name, adminerRelease.Version)
		if b, err = in.o.Sys.Download(ctx, adminerRelease.URL, pmaMaxBytes); err != nil {
			return err
		}
		if got := hash(b); got != adminerRelease.SHA256 {
			return fmt.Errorf("download has SHA-256 %s, want %s", got, adminerRelease.SHA256)
		}
		if _, err := in.writeFile(file, b, 0o644, rootRoot, false); err != nil {
			return err
		}
	}
	_, err := in.writeFile(AdminerDir+"/public/index.php", []byte(adminerIndex), 0o644, rootRoot, false)
	return err
}

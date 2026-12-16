<?php
/**
 * XCP server manager for FOSSBilling (ADM-DEV-05, ADR-0123).
 *
 * Copy this file to <fossbilling>/library/Server/Manager/Xcp.php. In FOSSBilling add a hosting server with the manager "XCP":
 *   Hostname  the panel's host name (or IP), Port the panel port (2443 by default), Secure ticked.
 *   Access hash (or Password)  an API token of an XCP admin or reseller, scope "write" (My account > API tokens).
 * A hosting plan is matched to an XCP package by the plan's name, or by the custom parameter "xcp_package" when it is set.
 *
 * Not run against a real FOSSBilling: written to the Server_Manager interface as published (13 abstract methods) and tested
 * against a stand-in of it (test/e2e/install/fossbilling.py).
 */
class Server_Manager_Xcp extends Server_Manager
{
    public static function getForm(): array
    {
        return ['label' => 'XCP'];
    }

    public function init()
    {
        if (empty($this->_config['host']) && empty($this->_config['ip'])) {
            throw new Server_Exception('The XCP server has no host name or address');
        }
        if ($this->token() === '') {
            throw new Server_Exception('The XCP server has no API token (put it in the access hash or the password)');
        }
    }

    private function token(): string
    {
        $t = trim((string) ($this->_config['accesshash'] ?? ''));
        return $t !== '' ? $t : trim((string) ($this->_config['password'] ?? ''));
    }

    private function base(): string
    {
        $host = !empty($this->_config['host']) ? $this->_config['host'] : $this->_config['ip'];
        $port = !empty($this->_config['port']) ? $this->_config['port'] : '2443';
        $scheme = 'https'; // the panel only speaks HTTPS; "Secure" decides whether its certificate is checked
        return $scheme . '://' . $host . ':' . $port;
    }

    /** One call to the API. Returns [status, decoded body]; status 0: no answer (the message is in the body). */
    private function call(string $method, string $path, $body = null): array
    {
        $ch = curl_init($this->base() . '/api/v1' . $path);
        $headers = ['Authorization: Bearer ' . $this->token(), 'Accept: application/json'];
        $opts = [
            CURLOPT_CUSTOMREQUEST => $method, CURLOPT_RETURNTRANSFER => true, CURLOPT_TIMEOUT => 60, CURLOPT_CONNECTTIMEOUT => 10,
            CURLOPT_FOLLOWLOCATION => false,
            // A panel with a self-signed certificate is reached with "Secure" unticked and https on the port: the check is off then.
            CURLOPT_SSL_VERIFYPEER => !empty($this->_config['secure']), CURLOPT_SSL_VERIFYHOST => !empty($this->_config['secure']) ? 2 : 0,
        ];
        if ($body !== null) {
            $headers[] = 'Content-Type: application/json';
            $opts[CURLOPT_POSTFIELDS] = json_encode($body);
        }
        $opts[CURLOPT_HTTPHEADER] = $headers;
        curl_setopt_array($ch, $opts);
        $raw = curl_exec($ch);
        if ($raw === false) {
            $err = curl_error($ch);
            curl_close($ch);
            return [0, ['detail' => $err]];
        }
        $status = (int) curl_getinfo($ch, CURLINFO_HTTP_CODE);
        curl_close($ch);
        return [$status, $raw === '' ? null : json_decode($raw, true)];
    }

    private function fail(int $status, $data): Server_Exception
    {
        if ($status === 0) {
            return new Server_Exception('XCP is not reachable: ' . ($data['detail'] ?? 'no answer'));
        }
        if ($status === 401) {
            return new Server_Exception('XCP refused the API token (401)');
        }
        $msg = is_array($data) ? ($data['detail'] ?? $data['title'] ?? '') : '';
        if (is_array($data) && !empty($data['errors']) && is_array($data['errors'])) {
            $parts = [];
            foreach ($data['errors'] as $e) {
                if (is_array($e) && isset($e['message'])) {
                    $parts[] = ($e['field'] ?? '') !== '' ? $e['field'] . ': ' . $e['message'] : $e['message'];
                }
            }
            if ($parts) {
                $msg = implode('; ', $parts);
            }
        }
        return new Server_Exception('XCP answered ' . $status . ($msg !== '' ? ': ' . $msg : ''));
    }

    private function package(Server_Package $package): string
    {
        $want = trim((string) ($package->getCustomValue('xcp_package') ?: $package->getName()));
        [$st, $d] = $this->call('GET', '/packages');
        if ($st !== 200) {
            throw $this->fail($st, $d);
        }
        foreach (($d['items'] ?? []) as $p) {
            if (strcasecmp($p['id'], $want) === 0 || strcasecmp($p['name'], $want) === 0) {
                return $p['id'];
            }
        }
        throw new Server_Exception('XCP has no package "' . $want . '"');
    }

    /** The account of a user name, or null. */
    private function find(Server_Account $account): ?array
    {
        $u = (string) $account->getUsername();
        if ($u === '') {
            throw new Server_Exception('The service has no user name');
        }
        [$st, $d] = $this->call('GET', '/accounts?search=' . rawurlencode($u));
        if ($st !== 200) {
            throw $this->fail($st, $d);
        }
        foreach (($d['items'] ?? []) as $a) {
            if ($a['username'] === $u) {
                return $a;
            }
        }
        return null;
    }

    private function need(Server_Account $account): array
    {
        $a = $this->find($account);
        if ($a === null) {
            throw new Server_Exception('XCP has no account named ' . $account->getUsername());
        }
        return $a;
    }

    private function done(int $status, $data, array $ok = [200, 202, 204]): bool
    {
        if (!in_array($status, $ok, true)) {
            throw $this->fail($status, $data);
        }
        return true;
    }

    public function getLoginUrl(?Server_Account $account = null)
    {
        return $this->base() . '/';
    }

    public function getResellerLoginUrl(?Server_Account $account = null)
    {
        return $this->base() . '/';
    }

    public function testConnection()
    {
        [$st, $d] = $this->call('GET', '/me');
        if ($st !== 200) {
            throw $this->fail($st, $d);
        }
        $role = $d['role'] ?? ($d['login']['role'] ?? '');
        if ($role !== '' && $role !== 'admin' && $role !== 'reseller') {
            throw new Server_Exception('The token belongs to a ' . $role . ': use the token of an admin or a reseller');
        }
        return true;
    }

    public function synchronizeAccount(Server_Account $account)
    {
        $this->need($account); // an account that is gone is an error; its state is XCP's
        return $account;
    }

    public function createAccount(Server_Account $account)
    {
        $domain = (string) $account->getDomain();
        if ($domain === '') {
            throw new Server_Exception('The service has no domain');
        }
        $pkg = $this->package($account->getPackage());
        [$st, $d] = $this->call('POST', '/accounts', [
            'username' => (string) $account->getUsername(), 'domain' => $domain, 'package_id' => $pkg,
            'email' => (string) $account->getClient()->getEmail(), 'password' => (string) $account->getPassword(),
        ]);
        return $this->done($st, $d, [200, 201, 202]);
    }

    public function suspendAccount(Server_Account $account)
    {
        $a = $this->need($account);
        if ($a['status'] === 'suspended') {
            return true;
        }
        [$st, $d] = $this->call('POST', '/accounts/' . rawurlencode($a['id']) . '/suspend', ['reason' => 'Suspended by FOSSBilling']);
        return $this->done($st, $d);
    }

    public function unsuspendAccount(Server_Account $account)
    {
        $a = $this->need($account);
        if ($a['status'] === 'active') {
            return true;
        }
        [$st, $d] = $this->call('POST', '/accounts/' . rawurlencode($a['id']) . '/unsuspend', new stdClass());
        return $this->done($st, $d);
    }

    public function cancelAccount(Server_Account $account)
    {
        $a = $this->find($account);
        if ($a === null) {
            return true; // already gone
        }
        [$st, $d] = $this->call('POST', '/accounts/' . rawurlencode($a['id']) . '/terminate', ['confirm' => $a['username']]);
        return $this->done($st, $d);
    }

    public function changeAccountPackage(Server_Account $account, Server_Package $package)
    {
        $a = $this->need($account);
        $pkg = $this->package($package);
        [$st, $d] = $this->call('PUT', '/accounts/' . rawurlencode($a['id']), [
            'package_id' => $pkg, 'email' => $a['email'], 'php_version' => $a['php_version'] ?? '',
        ]);
        return $this->done($st, $d, [200, 202]);
    }

    public function changeAccountPassword(Server_Account $account, string $newPassword)
    {
        $a = $this->need($account);
        [$st, $d] = $this->call('POST', '/accounts/' . rawurlencode($a['id']) . '/password', ['password' => $newPassword, 'must_change' => false]);
        return $this->done($st, $d, [200, 204]);
    }

    public function changeAccountUsername(Server_Account $account, string $newUsername)
    {
        $a = $this->need($account);
        [$st, $d] = $this->call('POST', '/accounts/' . rawurlencode($a['id']) . '/rename', ['username' => $newUsername]);
        return $this->done($st, $d, [200, 202]);
    }

    public function changeAccountDomain(Server_Account $account, string $newDomain)
    {
        throw new Server_Exception('XCP does not change the primary domain of an account: add the domain in the panel');
    }

    public function changeAccountIp(Server_Account $account, string $newIp)
    {
        throw new Server_Exception('XCP gives an account its address in the panel (IP addresses)');
    }
}

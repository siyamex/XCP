<?php
/**
 * XCP provisioning module for WHMCS (ADM-DEV-05, ADR-0112).
 *
 * Copy this folder to <whmcs>/modules/servers/xcp/. In WHMCS add a server of type "XCP":
 *   Hostname  the panel's host name (or IP), Port the panel port (2443 by default), Secure ticked.
 *   Password  an API token of an XCP admin or reseller, scope "write" (My account > API tokens).
 * In a product's Module Settings choose "XCP" and put the name (or the id) of an XCP package in the first option.
 *
 * Every function returns "success" or a message, as WHMCS expects.
 */

if (!defined('WHMCS')) {
    die('This file cannot be accessed directly');
}

function xcp_MetaData()
{
    return [
        'DisplayName' => 'XCP',
        'APIVersion' => '1.1',
        'RequiresServer' => true,
        'DefaultNonSSLPort' => '2443',
        'DefaultSSLPort' => '2443',
        'ServiceSingleSignOnLabel' => false,
    ];
}

function xcp_ConfigOptions()
{
    return [
        'Package' => [
            'Type' => 'text',
            'Size' => '40',
            'Description' => 'Name or id of the XCP package',
        ],
    ];
}

/** The base address of the API of the server of a service. */
function xcp_base(array $params)
{
    $host = $params['serverhostname'] !== '' ? $params['serverhostname'] : $params['serverip'];
    $port = $params['serverport'] !== '' ? $params['serverport'] : '2443';
    $scheme = !empty($params['serversecure']) ? 'https' : 'http';
    return $scheme . '://' . $host . ':' . $port . '/api/v1';
}

/** The API token: the server's password (or its access hash). */
function xcp_token(array $params)
{
    $t = trim((string) ($params['serverpassword'] ?? ''));
    if ($t === '') {
        $t = trim((string) ($params['serveraccesshash'] ?? ''));
    }
    return $t;
}

/**
 * One call to the API. Returns [status, decoded body]; status 0 means no answer (the message is in the body).
 * $verify is false only when the server has a self-signed certificate and the server's "secure" box is not ticked.
 */
function xcp_call(array $params, $method, $path, $body = null)
{
    $ch = curl_init(xcp_base($params) . $path);
    $headers = ['Authorization: Bearer ' . xcp_token($params), 'Accept: application/json'];
    $opts = [
        CURLOPT_CUSTOMREQUEST => $method,
        CURLOPT_RETURNTRANSFER => true,
        CURLOPT_TIMEOUT => 60,
        CURLOPT_CONNECTTIMEOUT => 10,
        CURLOPT_FOLLOWLOCATION => false,
        CURLOPT_SSL_VERIFYPEER => empty($params['serverinsecure']),
        CURLOPT_SSL_VERIFYHOST => empty($params['serverinsecure']) ? 2 : 0,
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
    $data = $raw === '' ? null : json_decode($raw, true);
    return [$status, $data];
}

/** The text of a failed answer. */
function xcp_error($status, $data)
{
    if ($status === 0) {
        return 'XCP is not reachable: ' . ($data['detail'] ?? 'no answer');
    }
    if ($status === 401) {
        return 'XCP refused the API token (401)';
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
    return 'XCP answered ' . $status . ($msg !== '' ? ': ' . $msg : '');
}

/** Finds the XCP package a product names: by id or by name. Returns [id, error]. */
function xcp_package(array $params)
{
    $want = trim((string) ($params['configoption1'] ?? ''));
    if ($want === '') {
        return [null, 'The product has no XCP package set (Module Settings)'];
    }
    list($st, $d) = xcp_call($params, 'GET', '/packages');
    if ($st !== 200) {
        return [null, xcp_error($st, $d)];
    }
    foreach (($d['items'] ?? []) as $p) {
        if (strcasecmp($p['id'], $want) === 0 || strcasecmp($p['name'], $want) === 0) {
            return [$p['id'], null];
        }
    }
    return [null, 'XCP has no package "' . $want . '"'];
}

/** Finds the account of a service by its user name. Returns [account, error]; account is null when there is none. */
function xcp_account(array $params)
{
    $u = (string) $params['username'];
    if ($u === '') {
        return [null, 'The service has no user name'];
    }
    list($st, $d) = xcp_call($params, 'GET', '/accounts?search=' . rawurlencode($u));
    if ($st !== 200) {
        return [null, xcp_error($st, $d)];
    }
    foreach (($d['items'] ?? []) as $a) {
        if ($a['username'] === $u) {
            return [$a, null];
        }
    }
    return [null, null];
}

/** An account that must be there. Returns [account, error]. */
function xcp_need(array $params)
{
    list($a, $err) = xcp_account($params);
    if ($err !== null) {
        return [null, $err];
    }
    if ($a === null) {
        return [null, 'XCP has no account named ' . $params['username']];
    }
    return [$a, null];
}

function xcp_TestConnection(array $params)
{
    list($st, $d) = xcp_call($params, 'GET', '/me');
    if ($st === 200) {
        $role = $d['role'] ?? ($d['login']['role'] ?? '');
        if ($role !== '' && $role !== 'admin' && $role !== 'reseller') {
            return ['success' => false, 'error' => 'The token belongs to a ' . $role . ': use the token of an admin or a reseller'];
        }
        return ['success' => true, 'error' => ''];
    }
    return ['success' => false, 'error' => xcp_error($st, $d)];
}

function xcp_CreateAccount(array $params)
{
    list($pkg, $err) = xcp_package($params);
    if ($err !== null) {
        return $err;
    }
    $domain = (string) $params['domain'];
    if ($domain === '') {
        return 'The service has no domain';
    }
    list($st, $d) = xcp_call($params, 'POST', '/accounts', [
        'username' => (string) $params['username'],
        'domain' => $domain,
        'package_id' => $pkg,
        'email' => (string) ($params['clientsdetails']['email'] ?? ''),
        'password' => (string) $params['password'],
    ]);
    if ($st !== 202 && $st !== 201 && $st !== 200) {
        return xcp_error($st, $d);
    }
    return 'success';
}

function xcp_SuspendAccount(array $params)
{
    list($a, $err) = xcp_need($params);
    if ($err !== null) {
        return $err;
    }
    if ($a['status'] === 'suspended') {
        return 'success';
    }
    list($st, $d) = xcp_call($params, 'POST', '/accounts/' . rawurlencode($a['id']) . '/suspend', ['reason' => (string) ($params['suspendreason'] ?? '')]);
    return ($st === 202 || $st === 200 || $st === 204) ? 'success' : xcp_error($st, $d);
}

function xcp_UnsuspendAccount(array $params)
{
    list($a, $err) = xcp_need($params);
    if ($err !== null) {
        return $err;
    }
    if ($a['status'] === 'active') {
        return 'success';
    }
    list($st, $d) = xcp_call($params, 'POST', '/accounts/' . rawurlencode($a['id']) . '/unsuspend', new stdClass());
    return ($st === 202 || $st === 200 || $st === 204) ? 'success' : xcp_error($st, $d);
}

function xcp_TerminateAccount(array $params)
{
    list($a, $err) = xcp_account($params);
    if ($err !== null) {
        return $err;
    }
    if ($a === null) {
        return 'success'; // already gone
    }
    list($st, $d) = xcp_call($params, 'POST', '/accounts/' . rawurlencode($a['id']) . '/terminate', ['confirm' => $a['username']]);
    return ($st === 202 || $st === 200 || $st === 204) ? 'success' : xcp_error($st, $d);
}

function xcp_ChangePassword(array $params)
{
    list($a, $err) = xcp_need($params);
    if ($err !== null) {
        return $err;
    }
    list($st, $d) = xcp_call($params, 'POST', '/accounts/' . rawurlencode($a['id']) . '/password', ['password' => (string) $params['password'], 'must_change' => false]);
    return ($st === 204 || $st === 200) ? 'success' : xcp_error($st, $d);
}

function xcp_ChangePackage(array $params)
{
    list($a, $err) = xcp_need($params);
    if ($err !== null) {
        return $err;
    }
    list($pkg, $err) = xcp_package($params);
    if ($err !== null) {
        return $err;
    }
    list($st, $d) = xcp_call($params, 'PUT', '/accounts/' . rawurlencode($a['id']), [
        'package_id' => $pkg,
        'email' => $a['email'],
        'php_version' => $a['php_version'] ?? '',
    ]);
    return ($st === 202 || $st === 200) ? 'success' : xcp_error($st, $d);
}

/** Lets WHMCS show the state of the account on the service page. */
function xcp_AdminServicesTabFields(array $params)
{
    list($a, $err) = xcp_account($params);
    if ($err !== null) {
        return ['XCP' => htmlspecialchars($err)];
    }
    if ($a === null) {
        return ['XCP' => 'No account of this name on the server yet'];
    }
    return [
        'XCP account' => htmlspecialchars($a['username'] . ' (' . $a['status'] . ')'),
        'XCP package' => htmlspecialchars((string) ($a['package_name'] ?? '')),
    ];
}

function xcp_AdminCustomButtonArray()
{
    return [];
}

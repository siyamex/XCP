package agent

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// ApacheGlobal are the server-wide web server settings (ADM-WEB-02). XCP
// writes them to /etc/apache2/xcp/global.conf, which xcp.conf includes
// first; an account's own settings (per-domain options, headers it sets)
// still win where they exist.
type ApacheGlobal struct {
	Timeout              int  // seconds a request may take to arrive or be answered
	KeepAlive            bool // persistent connections
	KeepAliveTimeout     int  // seconds an idle connection is kept
	MaxKeepAliveRequests int  // requests per connection; 0: no limit
	MaxRequestWorkers    int  // simultaneous requests (event MPM)
	HTTP2                bool
	Compression          bool   // gzip for text, scripts, JSON and SVG; off: never
	Nosniff              bool   // X-Content-Type-Options: nosniff
	FrameOptions         string // X-Frame-Options: "", SAMEORIGIN or DENY
	ReferrerPolicy       string // "", or a value of Referrer-Policy
	HideVersion          bool   // ServerTokens Prod, ServerSignature Off
	// TLS of the websites (ADM-SSL-04).
	TLSProfile     string // "": Ubuntu's; TLSIntermediate or TLSModern (Mozilla's profiles)
	OCSPStapling   bool
	HSTSMaxAgeDays int  // 0: no default; else sent over HTTPS where a site sends none
	HSTSSubdomains bool // includeSubDomains in the default
}

// TLS profiles, after Mozilla's server-side TLS recommendations.
const (
	TLSIntermediate = "intermediate" // TLS 1.2 and 1.3, forward-secret AEAD ciphers
	TLSModern       = "modern"       // TLS 1.3 only
	// IntermediateCiphers are Mozilla's intermediate TLS 1.2 ciphers.
	IntermediateCiphers = "ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256:ECDHE-ECDSA-AES256-GCM-SHA384:" +
		"ECDHE-RSA-AES256-GCM-SHA384:ECDHE-ECDSA-CHACHA20-POLY1305:ECDHE-RSA-CHACHA20-POLY1305:" +
		"DHE-RSA-AES128-GCM-SHA256:DHE-RSA-AES256-GCM-SHA384:DHE-RSA-CHACHA20-POLY1305"
	maxHSTSDays = 730
)

// Bounds and fixed values of the global settings.
const (
	ApacheGlobalConf  = "global.conf"
	threadsPerChild   = 25
	maxRequestWorkers = 4000
	HTTP2Module       = "/usr/lib/apache2/modules/mod_http2.so"
)

var referrerPolicies = []string{"no-referrer", "no-referrer-when-downgrade", "origin", "origin-when-cross-origin", "same-origin", "strict-origin", "strict-origin-when-cross-origin"}

// DefaultApacheGlobal is what Ubuntu's Apache does without XCP's file.
var DefaultApacheGlobal = ApacheGlobal{
	Timeout: 300, KeepAlive: true, KeepAliveTimeout: 5, MaxKeepAliveRequests: 100, MaxRequestWorkers: 150, Compression: true,
}

// CheckApacheGlobal validates the global settings (the panel uses it too).
func CheckApacheGlobal(g ApacheGlobal) error {
	switch {
	case g.Timeout < 10 || g.Timeout > 3600:
		return invalid("the timeout is 10 to 3600 seconds")
	case g.KeepAliveTimeout < 1 || g.KeepAliveTimeout > 300:
		return invalid("the keep-alive timeout is 1 to 300 seconds")
	case g.MaxKeepAliveRequests < 0 || g.MaxKeepAliveRequests > 100000:
		return invalid("requests per connection are 0 (no limit) to 100000")
	case g.MaxRequestWorkers < threadsPerChild || g.MaxRequestWorkers > maxRequestWorkers:
		return invalid("simultaneous requests are %d to %d", threadsPerChild, maxRequestWorkers)
	case g.FrameOptions != "" && g.FrameOptions != "SAMEORIGIN" && g.FrameOptions != "DENY":
		return invalid("X-Frame-Options is SAMEORIGIN, DENY or none")
	case g.ReferrerPolicy != "" && !slices.Contains(referrerPolicies, g.ReferrerPolicy):
		return invalid("%q is not a Referrer-Policy value", g.ReferrerPolicy)
	case g.TLSProfile != "" && g.TLSProfile != TLSIntermediate && g.TLSProfile != TLSModern:
		return invalid("the TLS profile is intermediate, modern or Ubuntu's")
	case g.HSTSMaxAgeDays < 0 || g.HSTSMaxAgeDays > maxHSTSDays:
		return invalid("the default HSTS lasts 0 (none) to %d days", maxHSTSDays)
	}
	return nil
}

func apacheOnOff(b bool) string {
	if b {
		return "On"
	}
	return "Off"
}

// renderApacheGlobal renders global.conf.
func renderApacheGlobal(g ApacheGlobal) string {
	var b strings.Builder
	b.WriteString("# Managed by XCP: global web server settings (ADM-WEB-02). Do not edit: changes are overwritten.\n")
	fmt.Fprintf(&b, "Timeout %d\nKeepAlive %s\nKeepAliveTimeout %d\nMaxKeepAliveRequests %d\n", g.Timeout, apacheOnOff(g.KeepAlive), g.KeepAliveTimeout, g.MaxKeepAliveRequests)
	servers := (g.MaxRequestWorkers + threadsPerChild - 1) / threadsPerChild
	fmt.Fprintf(&b, "<IfModule mpm_event_module>\n    ServerLimit %d\n    ThreadsPerChild %d\n    MaxRequestWorkers %d\n</IfModule>\n",
		servers, threadsPerChild, servers*threadsPerChild)
	if g.HTTP2 {
		b.WriteString("<IfModule !mod_http2.c>\n    LoadModule http2_module " + HTTP2Module + "\n</IfModule>\nProtocols h2 http/1.1\n")
	}
	if g.Compression {
		b.WriteString("<IfModule mod_deflate.c>\n    AddOutputFilterByType DEFLATE text/html text/plain text/css text/xml text/javascript application/javascript application/json application/xml image/svg+xml\n</IfModule>\n")
	} else {
		b.WriteString("SetEnv no-gzip 1\n")
	}
	var headers []string
	if g.Nosniff {
		headers = append(headers, `X-Content-Type-Options "nosniff"`)
	}
	if g.FrameOptions != "" {
		headers = append(headers, `X-Frame-Options "`+g.FrameOptions+`"`)
	}
	if g.ReferrerPolicy != "" {
		headers = append(headers, `Referrer-Policy "`+g.ReferrerPolicy+`"`)
	}
	if len(headers) > 0 {
		b.WriteString("<IfModule mod_headers.c>\n")
		for _, h := range headers {
			b.WriteString("    Header always setifempty " + h + "\n")
		}
		b.WriteString("</IfModule>\n")
	}
	if g.HideVersion {
		b.WriteString("ServerTokens Prod\nServerSignature Off\n")
	}
	renderTLS(&b, g)
	return b.String()
}

// SetApacheGlobal writes global.conf, checks Apache's configuration and
// reloads it; the old file comes back if the check or reload fails.
func (w *Web) SetApacheGlobal(ctx context.Context, g ApacheGlobal) (bool, error) {
	if err := CheckApacheGlobal(g); err != nil {
		return false, err
	}
	f := managedFile{dir: filepath.Dir(w.VhostDir), name: ApacheGlobalConf, content: []byte(renderApacheGlobal(g)), unit: apacheUnit, restartIf: staplingToggled}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.write(ctx, []managedFile{f}, w.PHPVersions())
}

// staplingToggled reports whether OCSP stapling goes on or off. mod_ssl
// (2.4.58) cannot drop its stapling cache in a graceful restart that
// follows a few others: its shared memory fails and Apache exits. A full
// restart is safe.
func staplingToggled(was, now []byte) bool {
	return bytes.Contains(was, []byte("SSLStaplingCache")) != bytes.Contains(now, []byte("SSLStaplingCache"))
}

// PHP-FPM process managers (ADM-WEB-06).
const (
	PMOndemand = "ondemand"
	PMDynamic  = "dynamic"
	PMStatic   = "static"
)

// checkPool validates a site's pool settings.
func checkPool(s Site) error {
	switch s.PM {
	case "", PMOndemand, PMDynamic, PMStatic:
	default:
		return invalid("the PHP process manager is ondemand, dynamic or static")
	}
	switch {
	case s.IdleTimeout > 3600:
		return invalid("PHP workers stay idle at most 3600 seconds")
	case s.MaxRequests > 100000:
		return invalid("a PHP worker serves at most 100000 requests")
	case s.TerminateTimeout > 3600:
		return invalid("a PHP request takes at most 3600 seconds")
	}
	return nil
}

// renderTLS renders the websites' TLS settings (ADM-SSL-04): they apply to
// every HTTPS virtual host, none of which sets its own.
func renderTLS(b *strings.Builder, g ApacheGlobal) {
	var lines []string
	switch g.TLSProfile {
	case TLSIntermediate:
		lines = append(lines, "SSLProtocol -all +TLSv1.2 +TLSv1.3", "SSLCipherSuite "+IntermediateCiphers, "SSLHonorCipherOrder off", "SSLSessionTickets off")
	case TLSModern:
		lines = append(lines, "SSLProtocol -all +TLSv1.3", "SSLHonorCipherOrder off", "SSLSessionTickets off")
	}
	if g.OCSPStapling {
		lines = append(lines, "SSLUseStapling On", `SSLStaplingCache "shmcb:${APACHE_RUN_DIR}/ssl_stapling(131072)"`, "SSLStaplingReturnResponderErrors off")
	}
	if len(lines) > 0 {
		b.WriteString("<IfModule mod_ssl.c>\n")
		for _, l := range lines {
			b.WriteString("    " + l + "\n")
		}
		b.WriteString("</IfModule>\n")
	}
	if g.HSTSMaxAgeDays > 0 {
		v := fmt.Sprintf("max-age=%d", g.HSTSMaxAgeDays*86400)
		if g.HSTSSubdomains {
			v += "; includeSubDomains"
		}
		fmt.Fprintf(b, "<IfModule mod_headers.c>\n    <If \"%%{HTTPS} == 'on'\">\n        Header always setifempty Strict-Transport-Security \"%s\"\n    </If>\n</IfModule>\n", v)
	}
}

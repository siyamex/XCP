package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The web application firewall (ADM-SEC-04, USR-WEB-10, ADR-0064):
// ModSecurity 2 with the OWASP CRS; its JSON audit log is read from the end.
const (
	ModSecModule   = "/usr/lib/apache2/modules/mod_security2.so"
	ModSecAuditLog = "/var/log/apache2/modsec_audit.log"
	ModSecConf     = "/etc/modsecurity/modsecurity.conf"
	CRSDir         = "/usr/share/modsecurity-crs"
	wafLogTail     = 8 << 20
	WAFLogMax      = 500
)

// ModSecConfig is XCP's ModSecurity configuration: off unless a site
// turns it on; relevant requests logged in JSON.
const ModSecConfig = `# Managed by XCP (ADR-0064). Changes are overwritten by xcp-install.
SecRuleEngine Off
SecRequestBodyAccess On
SecRequestBodyLimit 13107200
SecRequestBodyNoFilesLimit 131072
SecRequestBodyLimitAction ProcessPartial
SecResponseBodyAccess Off
SecTmpDir /tmp/
SecDataDir /var/cache/modsecurity
SecAuditEngine RelevantOnly
SecAuditLogRelevantStatus "^(?:5|4(?!04))"
SecAuditLogParts ABFHZ
SecAuditLogType Serial
SecAuditLogFormat JSON
SecAuditLog ` + ModSecAuditLog + `
SecArgumentSeparator &
SecCookieFormat 0
SecUnicodeMapFile unicode.mapping 20127
SecStatusEngine Off
`

// WAFState is what the firewall has on this server.
type WAFState struct {
	Installed  bool
	CRSVersion string
}

var crsVersionRe = regexp.MustCompile(`OWASP_CRS/([0-9.]+)`)

// WAFStatus reports whether ModSecurity and the CRS are installed.
func (w *Web) WAFStatus() WAFState {
	var st WAFState
	if _, err := os.Stat(w.modSecModule()); err != nil {
		return st
	}
	st.Installed = true
	if b, err := os.ReadFile(filepath.Join(CRSDir, "rules", "REQUEST-901-INITIALIZATION.conf")); err == nil {
		if m := crsVersionRe.FindSubmatch(b); m != nil {
			st.CRSVersion = string(m[1])
		}
	}
	return st
}

func (w *Web) modSecModule() string {
	if w.ModSecModule != "" {
		return w.ModSecModule
	}
	return ModSecModule
}

func (w *Web) modSecLog() string {
	if w.ModSecAuditLog != "" {
		return w.ModSecAuditLog
	}
	return ModSecAuditLog
}

// WAFRule is a rule that fired.
type WAFRule struct{ ID, Message string }

// WAFEntry is one logged request.
type WAFEntry struct {
	Time, Client, Host, Method, URI string
	Status                          int
	Rules                           []WAFRule
}

type modsecLine struct {
	Transaction struct {
		Time   string `json:"time"`
		Remote string `json:"remote_address"`
	} `json:"transaction"`
	Request struct {
		Line    string            `json:"request_line"`
		Headers map[string]string `json:"headers"`
	} `json:"request"`
	Response struct {
		Status int `json:"status"`
	} `json:"response"`
	AuditData struct {
		Messages []string `json:"messages"`
	} `json:"audit_data"`
}

var (
	ruleIDRe  = regexp.MustCompile(`\[id "(\d+)"\]`)
	ruleMsgRe = regexp.MustCompile(`\[msg "([^"]*)"\]`)
)

func parseModsecLine(b []byte) (WAFEntry, bool) {
	var l modsecLine
	if json.Unmarshal(b, &l) != nil {
		return WAFEntry{}, false
	}
	e := WAFEntry{Time: l.Transaction.Time, Client: l.Transaction.Remote, Status: l.Response.Status}
	for k, v := range l.Request.Headers {
		if strings.EqualFold(k, "host") {
			e.Host = strings.ToLower(strings.TrimSuffix(strings.Split(v, ":")[0], "."))
		}
	}
	parts := strings.SplitN(l.Request.Line, " ", 3)
	if len(parts) >= 2 {
		e.Method, e.URI = parts[0], parts[1]
	}
	for _, m := range l.AuditData.Messages {
		id := ruleIDRe.FindStringSubmatch(m)
		if id == nil {
			continue
		}
		r := WAFRule{ID: id[1]}
		if msg := ruleMsgRe.FindStringSubmatch(m); msg != nil {
			r.Message = msg[1]
		}
		e.Rules = append(e.Rules, r)
	}
	if len(e.URI) > 500 {
		e.URI = e.URI[:500] + "…"
	}
	return e, true
}

// WAFLog returns the newest entries of the audit log for these hosts (all
// of them when all is set).
func (w *Web) WAFLog(hosts []string, limit int, all bool) ([]WAFEntry, error) {
	if limit <= 0 || limit > WAFLogMax {
		limit = WAFLogMax
	}
	want := map[string]bool{}
	for _, h := range hosts {
		want[strings.ToLower(h)] = true
	}
	f, err := os.Open(w.modSecLog())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > wafLogTail {
		if _, err := f.Seek(fi.Size()-wafLogTail, io.SeekStart); err != nil {
			return nil, err
		}
	}
	br := bufio.NewReaderSize(f, 1<<20)
	var out []WAFEntry
	first := true
	for {
		line, err := br.ReadBytes('\n')
		// The first line may be cut by the seek: skip it unless it starts an entry.
		if len(line) > 0 && (!first || bytes.HasPrefix(line, []byte("{"))) {
			if e, ok := parseModsecLine(bytes.TrimSpace(line)); ok && (all || want[e.Host]) {
				out = append(out, e)
			}
		}
		first = false
		if err != nil {
			break
		}
	}
	slices.Reverse(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

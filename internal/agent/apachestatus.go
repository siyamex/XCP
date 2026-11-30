package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The web server's status (ADM-WEB-07) comes from mod_status. Ubuntu lets
// any local client read /server-status, which on a shared server includes
// the customers' PHP; XCP denies that location and answers only on its own,
// for local requests that carry a secret header, so nothing is logged with
// the secret. xcp-install writes status.conf (root only) with the secret.
const (
	ApacheStatusConf   = "status.conf"
	ApacheStatusPath   = "/xcp-server-status"
	ApacheStatusHeader = "X-XCP-Status"
	apacheStatusURL    = "http://127.0.0.1" + ApacheStatusPath + "?auto"
	apacheStatusLimit  = 64 << 10
)

var statusTokenRe = regexp.MustCompile(`%\{HTTP:` + ApacheStatusHeader + `\} == '([0-9a-f]{32,64})'`)

// RenderApacheStatusConf renders status.conf for a secret token (hex).
func RenderApacheStatusConf(token string) string {
	return "# Managed by XCP (xcp-install; ADM-WEB-07). Root only: it holds the secret of the status page.\n" +
		"<IfModule mod_status.c>\n" +
		"    ExtendedStatus On\n" +
		"    <Location /server-status>\n        Require all denied\n    </Location>\n" +
		"    <Location " + ApacheStatusPath + ">\n" +
		"        SetHandler server-status\n" +
		"        <RequireAll>\n            Require local\n" +
		"            Require expr \"%{HTTP:" + ApacheStatusHeader + "} == '" + token + "'\"\n" +
		"        </RequireAll>\n" +
		"    </Location>\n" +
		"</IfModule>\n"
}

// ApacheStatus is what mod_status reports.
type ApacheStatus struct {
	Available     bool
	MPM           string
	Uptime        time.Duration
	TotalAccesses int64
	TotalKB       int64
	ReqPerSec     float64
	BytesPerSec   float64
	BusyWorkers   int
	IdleWorkers   int
	Connections   int
	Slots         int            // scoreboard slots (open ones included)
	States        map[string]int // workers per state: reading, writing, keepalive, closing, waiting, starting, logging, graceful, other
}

var scoreboardStates = map[rune]string{
	'_': "waiting", 'S': "starting", 'R': "reading", 'W': "writing", 'K': "keepalive", 'D': "other",
	'C': "closing", 'L': "logging", 'G': "graceful", 'I': "other",
}

// parseApacheStatus parses mod_status's ?auto output.
func parseApacheStatus(text string) ApacheStatus {
	st := ApacheStatus{Available: true, States: map[string]int{}}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		i, _ := strconv.ParseInt(v, 10, 64)
		f, _ := strconv.ParseFloat(v, 64)
		switch k {
		case "ServerMPM":
			st.MPM = v
		case "Uptime", "ServerUptimeSeconds":
			st.Uptime = time.Duration(i) * time.Second
		case "Total Accesses":
			st.TotalAccesses = i
		case "Total kBytes":
			st.TotalKB = i
		case "ReqPerSec":
			st.ReqPerSec = f
		case "BytesPerSec":
			st.BytesPerSec = f
		case "BusyWorkers":
			st.BusyWorkers = int(i)
		case "IdleWorkers":
			st.IdleWorkers = int(i)
		case "ConnsTotal":
			st.Connections = int(i)
		case "Scoreboard":
			for _, r := range v {
				st.Slots++
				if s, ok := scoreboardStates[r]; ok {
					st.States[s]++
				}
			}
		}
	}
	return st
}

func (w *Web) statusConf() string {
	return filepath.Join(filepath.Dir(w.VhostDir), ApacheStatusConf)
}

// ApacheStatus asks mod_status for the server's status; Available is false
// when status.conf or the module is missing.
func (w *Web) ApacheStatus(ctx context.Context) (ApacheStatus, error) {
	b, err := os.ReadFile(w.statusConf())
	if errors.Is(err, fs.ErrNotExist) {
		return ApacheStatus{}, nil
	}
	if err != nil {
		return ApacheStatus{}, err
	}
	m := statusTokenRe.FindSubmatch(b)
	if m == nil {
		return ApacheStatus{}, nil
	}
	url := w.StatusURL
	if url == "" {
		url = apacheStatusURL
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ApacheStatus{}, err
	}
	req.Header.Set(ApacheStatusHeader, string(m[1]))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return ApacheStatus{}, fmt.Errorf("apache status: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, apacheStatusLimit))
	if err != nil {
		return ApacheStatus{}, err
	}
	if res.StatusCode == http.StatusNotFound || !strings.Contains(string(body), "Scoreboard:") {
		return ApacheStatus{}, nil // mod_status is off
	}
	if res.StatusCode != http.StatusOK {
		return ApacheStatus{}, fmt.Errorf("apache status: %s", res.Status)
	}
	return parseApacheStatus(string(body)), nil
}

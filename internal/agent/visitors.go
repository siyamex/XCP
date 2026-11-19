package agent

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// GoAccessPath makes the visitor reports (USR-STAT-02, ADR-0049).
const GoAccessPath = "/usr/bin/goaccess"

// Bounds of a visitor report.
const (
	VisitorMaxDays   = 31
	VisitorMaxReport = 24 << 20
	visitorMaxInput  = 2 << 30 // log bytes read for one report
	visitorRotated   = 31      // rotated logs looked at: .1 to .31(.gz)
	visitorTimeout   = 2 * time.Minute
)

// VisitorReport renders GoAccess's HTML report of an account's website
// visits in the last days (of what the rotated logs still hold): of one of
// its domains, or of all when domain is "". The lines are picked here and
// piped to GoAccess, which sees nothing else.
func (w *Web) VisitorReport(ctx context.Context, username, domain string, days int, now time.Time) ([]byte, error) {
	if days < 1 || days > VisitorMaxDays {
		return nil, invalid("days: 1 to %d", VisitorMaxDays)
	}
	if domain != "" {
		d, err := validate.Domain(strings.TrimPrefix(domain, "*."))
		if err != nil || (d != domain && "*."+d != domain) {
			return nil, invalid("%q is not a domain", domain)
		}
	}
	root, name, err := w.logFile(username, LogAccess)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	pr, pw := io.Pipe()
	go func() { _ = pw.CloseWithError(visitorLines(root, name, domain, cutoff, pw)) }()
	defer pr.Close()

	title := "Visitors of " + username
	if domain != "" {
		title = "Visitors of " + domain
	}
	res, err := w.Run.Run(ctx, execx.Cmd{
		Path:  GoAccessPath,
		Args:  []string{"--log-format=VCOMBINED", "--no-global-config", "--no-progress", "--html-report-title=" + title, "-o", "html", "-"},
		Stdin: pr, Timeout: visitorTimeout, MaxOutput: VisitorMaxReport + 1,
	})
	if err != nil {
		return nil, fmt.Errorf("goaccess: %w", err)
	}
	if len(res.Stdout) > VisitorMaxReport || res.Truncated {
		return nil, invalid("the report is too big; choose fewer days or one domain")
	}
	return res.Stdout, nil
}

// logFiles is an access log and its rotated copies, oldest first:
// .31.gz ... .2.gz, .1, then the current log.
func logFiles(root *fsx.Root, name string) []string {
	var files []string
	for i := visitorRotated; i >= 1; i-- {
		for _, n := range []string{fmt.Sprintf("%s.%d.gz", name, i), fmt.Sprintf("%s.%d", name, i)} {
			if fi, err := root.Lstat(n); err == nil && fi.Mode().IsRegular() {
				files = append(files, n)
			}
		}
	}
	return append(files, name)
}

// visitorLines writes to w the lines of an access log and its rotated
// copies, oldest first, that are of domain ("" = any) and not older than
// cutoff; at most visitorMaxInput bytes of log are read.
func visitorLines(root *fsx.Root, name, domain string, cutoff time.Time, w io.Writer) error {
	bw := bufio.NewWriterSize(w, 64<<10)
	prefix := []byte(domain + ":")
	var read int64
	feed := func(n string) error {
		f, err := root.Open(n)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer f.Close()
		var r io.Reader = f
		if strings.HasSuffix(n, ".gz") {
			gz, err := gzip.NewReader(f)
			if err != nil {
				return nil // a broken archive is skipped
			}
			defer gz.Close()
			r = gz
		}
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := sc.Bytes()
			read += int64(len(line)) + 1
			if read > visitorMaxInput {
				return nil
			}
			if domain != "" && !bytes.HasPrefix(line, prefix) {
				continue
			}
			if t, ok := logTime(line); !ok || t.Before(cutoff) {
				continue
			}
			if _, err := bw.Write(line); err != nil {
				return err
			}
			if err := bw.WriteByte('\n'); err != nil {
				return err
			}
		}
		return nil
	}
	for _, n := range logFiles(root, name) {
		if err := feed(n); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// logTime reads a combined log line's time: "[19/Nov/2026:10:00:00 +0000]".
func logTime(line []byte) (time.Time, bool) {
	i := bytes.IndexByte(line, '[')
	if i < 0 || len(line) < i+28 {
		return time.Time{}, false
	}
	t, err := time.Parse("02/Jan/2006:15:04:05 -0700", string(line[i+1:i+27]))
	return t, err == nil
}

package agent

import (
	"bytes"
	"errors"
	"io"
	"io/fs"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// Limits of the log viewers (USR-STAT-03, ADR-0012).
const (
	LogMaxLines    = 1000
	LogMaxContains = 200
	LogMaxChunk    = 1 << 20
	logScanMax     = 64 << 20 // how far back a tail looks for matching lines
	logBlock       = 64 << 10
)

// Log kinds.
const (
	LogAccess = "access"
	LogError  = "error"
	// LogPHP is the error log's PHP messages (USR-STAT-04): PHP-FPM's
	// workers send them to Apache, which logs them as "PHP message: ...".
	LogPHP = "php"
	// LogSlow is PHP-FPM's slow log of the account's pools: the stack of
	// requests that ran longer than SlowlogTimeout, written by the root
	// FPM master into the log folder.
	LogSlow = "slow"
)

// phpMark is how Apache's error log shows a PHP message.
const phpMark = "PHP message:"

// LogKinds are the logs of an account.
var LogKinds = []string{LogAccess, LogError, LogPHP, LogSlow}

func (w *Web) logFile(username, kind string) (*fsx.Root, string, error) {
	if validate.Username(username) != nil {
		return nil, "", invalid("%q is not an account name", username)
	}
	file := kind
	switch kind {
	case LogAccess, LogError:
	case LogPHP:
		file = LogError
	case LogSlow:
		file = "php-slow"
	default:
		return nil, "", invalid("log %q: want access, error, php or slow", kind)
	}
	u, err := lookup(username)
	if err != nil {
		return nil, "", err
	}
	if u == nil || u.Name != AccountMarker {
		return nil, "", ErrNotOurUser
	}
	root, err := fsx.OpenRoot(w.LogDir)
	if err != nil {
		return nil, "", err
	}
	return root, username + "." + file + ".log", nil
}

// TailLog returns the last lines of an account's access or error log, oldest
// first; with contains, only lines holding that text. A missing log is empty.
func (w *Web) TailLog(username, kind string, lines int, contains string) ([]string, error) {
	if lines < 1 || lines > LogMaxLines {
		return nil, invalid("lines: 1 to %d", LogMaxLines)
	}
	if len(contains) > LogMaxContains || bytes.ContainsAny([]byte(contains), "\r\n") {
		return nil, invalid("the search text is one line of at most %d bytes", LogMaxContains)
	}
	root, name, err := w.logFile(username, kind)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if kind == LogPHP {
		return tailLines(f, fi.Size(), lines, phpMark, contains)
	}
	return tailLines(f, fi.Size(), lines, contains)
}

// tailLines returns the last lines of r (size bytes) holding every one of
// contains, oldest first.
func tailLines(r io.ReaderAt, end int64, lines int, contains ...string) ([]string, error) {
	match := func(l []byte) bool {
		for _, c := range contains {
			if !bytes.Contains(l, []byte(c)) {
				return false
			}
		}
		return true
	}
	var found [][]byte // newest first
	var carry []byte   // the start of a line that began in the block before
	for pos := end; pos > 0 && end-pos < logScanMax && len(found) < lines; {
		n := min(int64(logBlock), pos)
		pos -= n
		buf := make([]byte, n, int(n)+len(carry))
		if _, err := r.ReadAt(buf, pos); err != nil {
			return nil, err
		}
		buf = append(buf, carry...)
		parts := bytes.Split(buf, []byte("\n"))
		carry = parts[0] // may continue further back
		for i := len(parts) - 1; i >= 1 && len(found) < lines; i-- {
			if len(parts[i]) > 0 && match(parts[i]) {
				found = append(found, parts[i])
			}
		}
		if pos == 0 && len(carry) > 0 && len(found) < lines && match(carry) {
			found = append(found, carry)
		}
	}
	out := make([]string, len(found))
	for i, l := range found {
		out[len(found)-1-i] = string(l)
	}
	return out, nil
}

// ReadLog returns up to length bytes of an account's log from offset, and
// the log's size, for downloading it in parts.
func (w *Web) ReadLog(username, kind string, offset, length int64) ([]byte, int64, error) {
	if offset < 0 || length < 1 || length > LogMaxChunk {
		return nil, 0, invalid("offset and length: a part of at most %d bytes", LogMaxChunk)
	}
	root, name, err := w.logFile(username, kind)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	f, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	buf := make([]byte, min(length, max(fi.Size()-offset, 0)))
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	return buf[:n], fi.Size(), nil
}

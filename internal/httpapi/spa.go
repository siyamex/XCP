package httpapi

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// spa serves the web UI: real files when they exist, otherwise index.html,
// so client-side routes like /account/security work on reload.
func (s *Server) spa() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if s.showSite(w, r) {
			return
		}
		if s.UI == nil {
			http.Error(w, "web UI not built: run `npm ci && npm run build` in web/, then rebuild xcp-api", http.StatusServiceUnavailable)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if fi, err := fs.Stat(s.UI, name); err == nil && !fi.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					// Vite puts a content hash in every asset name, so they never change.
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					if gz := s.gzipped(name); gz != nil {
						w.Header().Set("Vary", "Accept-Encoding")
						if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
							w.Header().Set("Content-Encoding", "gzip")
							http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(gz))
							return
						}
					}
				}
				http.ServeFileFS(w, r, s.UI, name) //nolint:gosec // G703: name is cleaned and fs.FS cannot leave its root
				return
			}
			if strings.HasPrefix(name, "assets/") {
				http.NotFound(w, r) // a missing asset must not turn into index.html
				return
			}
		}
		index, err := fs.ReadFile(s.UI, "index.html")
		if errors.Is(err, fs.ErrNotExist) {
			http.Error(w, "web UI not built: run `npm ci && npm run build` in web/, then rebuild xcp-api", http.StatusServiceUnavailable)
			return
		}
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		// A fresh nonce lets the code editor (CodeMirror) add its own <style>
		// element; nothing else may add styles, and scripts stay 'self' only.
		nonce := styleNonce()
		w.Header().Set("Content-Security-Policy", cspPolicy("'nonce-"+nonce+"'"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		meta := []byte(`<meta name="csp-nonce" content="` + nonce + `">`)
		_, _ = w.Write(bytes.Replace(index, []byte("<head>"), append([]byte("<head>"), meta...), 1))
	})
}

// gzipped is a script or stylesheet of the UI, compressed once and kept: a fifth of the bytes on a slow line. nil: any other file.
func (s *Server) gzipped(name string) []byte {
	if !strings.HasSuffix(name, ".js") && !strings.HasSuffix(name, ".css") {
		return nil
	}
	if v, ok := s.uiGzip.Load(name); ok {
		return v.([]byte)
	}
	data, err := fs.ReadFile(s.UI, name)
	if err != nil {
		return nil
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_, _ = z.Write(data) // a bytes.Buffer takes every write
	_ = z.Close()
	s.uiGzip.Store(name, b.Bytes())
	return b.Bytes()
}

// styleNonce returns a random CSP nonce for one HTML response.
func styleNonce() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return base64.StdEncoding.EncodeToString(b)
}

// cspPolicy is the Content-Security-Policy, with extra style sources
// (an HTML page's nonce) when given.
func cspPolicy(styles string) string {
	style := ""
	if styles != "" {
		style = " style-src 'self' " + styles + ";"
	}
	return "default-src 'self'; img-src 'self' data:;" + style + " object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"
}

package ssl

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/acme"
)

// A CA that has issued the certificate but does not find it at first.
func TestCertificateNotFoundAtFirst(t *testing.T) {
	certWait = time.Millisecond
	t.Cleanup(func() { certWait = 3 * time.Second })
	for name, tc := range map[string]struct {
		missing int
		ok      bool
	}{"found at once": {0, true}, "found later": {2, true}, "never": {99, false}} {
		t.Run(name, func(t *testing.T) {
			fetched := 0
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Replay-Nonce", "n")
				w.Header().Set("Location", srv.URL+"/finalize") // also the order's own address
				switch r.URL.Path {
				case "/dir":
					fmt.Fprintf(w, `{"newNonce":"%[1]s/nonce","newAccount":"%[1]s/acct","newOrder":"%[1]s/order"}`, srv.URL)
				case "/order", "/finalize":
					if r.URL.Path == "/order" {
						w.WriteHeader(http.StatusCreated)
					}
					fmt.Fprintf(w, `{"status":"valid","finalize":"%[1]s/finalize","certificate":"%[1]s/cert"}`, srv.URL)
				case "/cert":
					if fetched++; fetched <= tc.missing {
						w.Header().Set("Content-Type", "application/problem+json")
						w.WriteHeader(http.StatusNotFound)
						fmt.Fprint(w, `{"type":"urn:ietf:params:acme:error:malformed","detail":"Certificate not found"}`)
						return
					}
					_ = pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: []byte("der")})
				default:
					fmt.Fprint(w, `{"status":"valid"}`)
				}
			}))
			defer srv.Close()
			key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			a := &acmeIssuer{client: &acme.Client{Key: key, DirectoryURL: srv.URL + "/dir"}}
			got, err := a.Issue(context.Background(), []string{"example.com"}, key)
			if (err == nil) != tc.ok || tc.ok && !strings.Contains(got, "BEGIN CERTIFICATE") {
				t.Fatalf("%q %v", got, err)
			}
			if want := min(tc.missing, certTries) + 1; fetched != want {
				t.Fatalf("asked %d times, want %d", fetched, want)
			}
		})
	}
}

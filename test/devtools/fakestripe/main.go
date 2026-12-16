// Command fakestripe stands in for Stripe on a development machine, so the store can be tried end to end without Stripe keys:
//
//	go run ./test/devtools/fakestripe                       # listens on 127.0.0.1:9911
//	XCP_STRIPE_API=http://127.0.0.1:9911 xcp-api ...        # the panel talks to it instead of Stripe
//	save any sk_... key, the secret given by -secret (default whsec_fake) and the store address in the panel's Store and billing page
//
// A checkout opens a page with Pay and Cancel; Pay sends the panel a correctly signed "paid" event and returns to the store, like Stripe does.
// It keeps everything in memory and is not for production.
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"html"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type checkout struct {
	order, currency, success, cancel string
	amount                           int64
}

func main() {
	listen := flag.String("listen", "127.0.0.1:9911", "address to listen on")
	hook := flag.String("webhook", "http://127.0.0.1:8080/api/v1/store/stripe-webhook", "the panel's webhook address")
	secret := flag.String("secret", "whsec_fake", "the webhook signing secret saved in the panel")
	flag.Parse()
	var mu sync.Mutex
	sessions := map[string]checkout{}
	n := 0

	http.HandleFunc("POST /v1/checkout/sessions", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		amount, _ := strconv.ParseInt(r.PostForm.Get("line_items[0][price_data][unit_amount]"), 10, 64)
		mu.Lock()
		n++
		id := fmt.Sprintf("cs_fake_%d_%d", time.Now().Unix(), n)
		sessions[id] = checkout{
			order: r.PostForm.Get("client_reference_id"), currency: r.PostForm.Get("line_items[0][price_data][currency]"),
			success: r.PostForm.Get("success_url"), cancel: r.PostForm.Get("cancel_url"), amount: amount,
		}
		mu.Unlock()
		log.Printf("checkout %s for order %s: %d", id, r.PostForm.Get("client_reference_id"), amount)
		fmt.Fprintf(w, `{"id":%q,"url":"http://%s/pay/%s"}`, id, *listen, id)
	})
	http.HandleFunc("POST /v1/refunds", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("refund of %s", r.FormValue("payment_intent"))
		fmt.Fprint(w, `{"id":"re_fake","status":"succeeded"}`)
	})
	http.HandleFunc("GET /pay/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		c, ok := sessions[r.PathValue("id")]
		mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><title>Fake Stripe</title><body style="font-family:sans-serif;max-width:30rem;margin:3rem auto">
<h1>Fake Stripe checkout</h1><p>Order %s: <b>%.2f %s</b></p><p>Nothing is charged: this is a development stand-in.</p>
<form method=post><button style="padding:.6rem 1.2rem">Pay</button> <a href="%s">Cancel</a></form>`,
			html.EscapeString(c.order), float64(c.amount)/100, html.EscapeString(c.currency), html.EscapeString(c.cancel))
	})
	http.HandleFunc("POST /pay/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		mu.Lock()
		c, ok := sessions[id]
		mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		body := fmt.Sprintf(`{"id":"evt_%s","type":"checkout.session.completed","data":{"object":{"id":%q,"payment_status":"paid","amount_total":%d,"currency":%q,"client_reference_id":%q,"payment_intent":"pi_%s"}}}`,
			id, id, c.amount, c.currency, c.order, id)
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		m := hmac.New(sha256.New, []byte(*secret))
		m.Write([]byte(ts + "." + body))
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, *hook, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Stripe-Signature", "t="+ts+",v1="+hex.EncodeToString(m.Sum(nil)))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, "the panel did not answer: "+err.Error(), http.StatusBadGateway)
			return
		}
		res.Body.Close()
		log.Printf("paid %s: the panel answered %d", id, res.StatusCode)
		if res.StatusCode >= 300 {
			http.Error(w, fmt.Sprintf("the panel refused the event (%d): is the webhook secret the same?", res.StatusCode), http.StatusBadGateway)
			return
		}
		http.Redirect(w, r, c.success, http.StatusSeeOther)
	})
	log.Printf("fake Stripe on http://%s (events go to %s)", *listen, *hook)
	log.Fatal(http.ListenAndServe(*listen, nil))
}

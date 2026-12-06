// Package login signs the sync client in through the browser (RFC 8252):
// a loopback redirect on 127.0.0.1 plus PKCE (RFC 7636). The KumoKeep
// password is never typed into the client.
package login

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
)

var (
	ErrDenied  = errors.New("the sign-in was denied in the browser")
	ErrTimeout = errors.New("timed out waiting for the browser")
)

// Request describes a sign-in.
type Request struct {
	DeviceName string
	// Open shows the approval URL to the user (opens the browser and/or
	// prints it).
	Open func(approvalURL string)
	// Page texts for the browser tab after the redirect.
	DoneTitle, DoneText, DeniedText string
	Timeout                         time.Duration
}

// Login runs the flow and stores the refresh token through c.
func Login(ctx context.Context, c *api.Client, r Request) (api.Device, error) {
	if r.Timeout == 0 {
		r.Timeout = 10 * time.Minute
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return api.Device{}, err
	}
	defer ln.Close()
	redirectURI := fmt.Sprintf("http://%s/callback", ln.Addr())

	verifier := random(32) // 43 base64url characters
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := random(16)

	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/callback" {
			http.NotFound(w, req)
			return
		}
		q := req.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "unexpected state", http.StatusBadRequest)
			return
		}
		res := result{code: q.Get("code")}
		text := r.DoneText
		if q.Get("error") != "" || res.code == "" {
			res = result{err: ErrDenied}
			text = r.DeniedText
		}
		select {
		case results <- res:
		default: // already answered
		}
		page(w, r.DoneTitle, text)
	})}
	go srv.Serve(ln)
	defer srv.Close()

	q := url.Values{
		"device_name":           {r.DeviceName},
		"device_kind":           {"desktop"},
		"scope":                 {"files vault.backup"}, // the vault box is unticked unless the user ticks it
		"redirect_uri":          {redirectURI},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {state},
	}
	r.Open(c.Server() + "/devices/authorize?" + q.Encode())

	timer := time.NewTimer(r.Timeout)
	defer timer.Stop()
	select {
	case res := <-results:
		if res.err != nil {
			return api.Device{}, res.err
		}
		return c.ExchangeCode(ctx, res.code, verifier, redirectURI)
	case <-timer.C:
		return api.Device{}, ErrTimeout
	case <-ctx.Done():
		return api.Device{}, ctx.Err()
	}
}

func page(w http.ResponseWriter, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>%[1]s</title>
<style>body{font:16px system-ui,sans-serif;display:grid;place-items:center;min-height:90vh;margin:0;background:#0f1115;color:#e7e9ee}
main{max-width:28rem;padding:2rem;text-align:center}h1{font-size:1.3rem}</style>
<main><h1>%[1]s</h1><p>%[2]s</p></main>`, html.EscapeString(title), html.EscapeString(text))
}

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

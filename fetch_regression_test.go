package browser_test

import (
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

// TestRedirectChainGzipCookiesAndNonASCIIHeaderDoNotCrashEngine reproduces the
// Google SignUp fetch shape: a redirect chain with gzip bodies, a Set-Cookie
// storm and non-ASCII response header bytes. Completing one of those fetches
// must not trap the wasm engine.
func TestRedirectChainGzipCookiesAndNonASCIIHeaderDoNotCrashEngine(t *testing.T) {
	requireFull(t)
	ctx := t.Context()
	finalMarker := "signup-ready"
	cookieCounter := regexp.MustCompile(`cookies-(\d+)`)

	gzipPage := func(w http.ResponseWriter, status int, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(status)
		zw := gzip.NewWriter(w)
		_, _ = zw.Write([]byte(body))
		_ = zw.Close()
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SignUp":
			for i := 0; i < 12; i++ {
				w.Header().Add("Set-Cookie", fmt.Sprintf("c%d=v%d; Path=/; HttpOnly", i, i))
			}
			// A raw non-ASCII byte in a response header must be passed to the
			// component in its isomorphic form, never as invalid UTF-8.
			w.Header()["X-Note"] = []string{"caf\xe9"}
			w.Header().Set("Location", "/lifecycle/steps/signup/name?hl=en")
			gzipPage(w, http.StatusFound, `<html><body>redirecting</body></html>`)
		case "/lifecycle/steps/signup/name":
			for i := 0; i < 12; i++ {
				w.Header().Add("Set-Cookie", fmt.Sprintf("d%d=v%d; Path=/", i, i))
			}
			w.Header()["X-Note"] = []string{"caf\xc3\xa9"}
			cookies := 0
			for _, pair := range strings.Split(r.Header.Get("Cookie"), ";") {
				if strings.TrimSpace(pair) != "" {
					cookies++
				}
			}
			body := `<html><body>` +
				strings.Repeat("<span>row</span>", 2000) +
				`<p id="marker">` + finalMarker + `</p><p>cookies-` + strconv.Itoa(cookies) + `</p></body></html>`
			gzipPage(w, http.StatusOK, body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	session, err := (browser.Client{AnyHost: true}).Open(ctx, u.Hostname())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close(context.Background()) }()

	tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+"/SignUp?hl=en")); err != nil {
		t.Fatal(err)
	}
	if _, err := session.WaitFor(ctx, tab, 50*time.Millisecond); err != nil {
		t.Fatalf("WaitFor after redirect chain: %v", err)
	}
	text, err := bindings.Unwrap(tab.Text(ctx))
	if err != nil {
		t.Fatalf("Text after redirect chain: %v", err)
	}
	if !strings.Contains(text, finalMarker) {
		t.Fatalf("page did not render: %q", text)
	}
	match := cookieCounter.FindStringSubmatch(text)
	if len(match) != 2 {
		t.Fatalf("cookie count missing from page: %q", text)
	}
	count, err := strconv.Atoi(match[1])
	if err != nil || count < 12 {
		t.Fatalf("cookies sent on final hop = %q, want at least 12", match[1])
	}
}

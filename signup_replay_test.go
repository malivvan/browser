package browser_test

import (
	"context"
	_ "embed"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

// TestGoogleSignupReplay replays the exact bytes Google served for the SignUp
// name step, then bisects the content (truncations, script stripping) to find
// what makes complete-fetch trap. Runs when EIDOS_LIVE_TESTS=1.
func TestGoogleSignupReplay(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	scriptRe := regexp.MustCompile(`(?s)<script\b.*?</script>\s*`)
	styleRe := regexp.MustCompile(`(?s)<style\b.*?</style>\s*`)
	noScript := scriptRe.ReplaceAll(raw, nil)
	noStyle := styleRe.ReplaceAll(raw, nil)
	neither := scriptRe.ReplaceAll(noStyle, nil)

	mux := http.NewServeMux()
	serve := func(body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(body)
		}
	}
	mux.HandleFunc("/full", serve(raw))
	mux.HandleFunc("/half", serve(raw[:len(raw)/2]))
	mux.HandleFunc("/quarter", serve(raw[:len(raw)/4]))
	mux.HandleFunc("/noscript", serve(noScript))
	mux.HandleFunc("/nostyle", serve(noStyle))
	mux.HandleFunc("/neither", serve(neither))
	server := httptest.NewServer(mux)
	defer server.Close()

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/quarter", "/half", "/full", "/noscript", "/nostyle", "/neither"} {
		path := path
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			session, err := (browser.Client{AnyHost: true}).Open(ctx, u.Hostname())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = session.Close(context.Background()) }()
			tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+path)); err != nil {
				t.Fatalf("Goto: %v", err)
			}
			if _, err := session.WaitFor(ctx, tab, time.Second); err != nil {
				t.Fatalf("WaitFor: %v", err)
			}
			text, err := bindings.Unwrap(tab.Text(ctx))
			if err != nil {
				t.Fatalf("Text: %v", err)
			}
			t.Logf("%s rendered fine, text head %.80q", path, strings.TrimSpace(text))
		})
	}
}

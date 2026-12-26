package browser_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

// TestBodyShapeCliff separates response body size from DOM node count: a
// 1.5MB page built from one huge text node, the same size as many small
// nodes, and a small body with many nodes. Runs when EIDOS_LIVE_TESTS=1.
func TestBodyShapeCliff(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	const big = 1500 << 10
	cases := []struct {
		name string
		html string
	}{
		{"1.5MB-one-text-node", "<html><head><title>t</title></head><body><div id=m>" + strings.Repeat("x", big) + "MARKER-OK</div></body></html>"},
		{"1.5MB-comment", "<html><head><title>t</title></head><body><!--" + strings.Repeat("x", big) + "--><p id=m>MARKER-OK</p></body></html>"},
		{"30k-nodes-small-body", "<html><head><title>t</title></head><body>" + strings.Repeat("<span>i</span>", 30000) + "<p id=m>MARKER-OK</p></body></html>"},
		{"120k-nodes-small-body", "<html><head><title>t</title></head><body>" + strings.Repeat("<b>i</b>", 120000) + "<p id=m>MARKER-OK</p></body></html>"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(tc.html))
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
			if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+"/")); err != nil {
				t.Fatalf("Goto: %v", err)
			}
			if _, err := session.WaitFor(ctx, tab, time.Second); err != nil {
				t.Fatalf("WaitFor: %v", err)
			}
			text, err := bindings.Unwrap(tab.Text(ctx))
			if err != nil {
				t.Fatalf("Text: %v", err)
			}
			if !strings.Contains(text, "MARKER-OK") {
				t.Fatalf("marker missing: %.100q", text)
			}
			t.Logf("%s rendered fine (%d bytes)", tc.name, len(tc.html))
		})
	}
}

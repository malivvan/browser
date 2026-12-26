package browser_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

// TestResponseBodySizeCliff finds the response body size above which the
// engine's complete-fetch traps. It runs only when EIDOS_LIVE_TESTS is set.
func TestResponseBodySizeCliff(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	sizes := []int{256 << 10, 600 << 10, 900 << 10, 1100 << 10, 1197557, 1500 << 10, 3000 << 10}
	for _, size := range sizes {
		name := fmt.Sprintf("%dKB", size>>10)
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()

			marker := "size-cliff-" + strconv.Itoa(size)
			var body strings.Builder
			body.WriteString("<html><head><title>cliff</title></head><body>")
			filler := "<p>filler line with padding text</p>"
			for body.Len()+len(filler) <= size && body.Len() < size {
				body.WriteString(filler)
			}
			for body.Len() < size {
				body.WriteByte('x')
			}
			body.WriteString("<p id=marker>" + marker + "</p></body></html>")
			html := body.String()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(html))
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
				t.Fatalf("size %d: Goto: %v", size, err)
			}
			if _, err := session.WaitFor(ctx, tab, time.Second); err != nil {
				t.Fatalf("size %d: WaitFor: %v", size, err)
			}
			text, err := bindings.Unwrap(tab.Text(ctx))
			if err != nil {
				t.Fatalf("size %d: Text: %v", size, err)
			}
			if !strings.Contains(text, marker) {
				t.Fatalf("size %d: marker missing, got %.100q", size, text)
			}
			t.Logf("size %d rendered fine", size)
		})
	}
}

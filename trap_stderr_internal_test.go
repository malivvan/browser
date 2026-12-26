package browser

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/malivvan/browser/bindings"
	"github.com/samyfodil/wazy"
	"github.com/samyfodil/wazy/imports/wasip2"
)

// TestTrapStderrCapture replicates Client.Open with a captured WASI stderr so
// the guest's Rust panic message and source location are visible. It serves
// /tmp/signup_engine.html[:EIDOS_TRAP_LIMIT] (default 920000 bytes) locally.
func TestTrapStderrCapture(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	limit := 920000
	if spec := strings.TrimSpace(os.Getenv("EIDOS_TRAP_LIMIT")); spec != "" {
		n, err := strconv.Atoi(spec)
		if err != nil {
			t.Fatal(err)
		}
		limit = n
	}
	if limit > 0 && limit < len(raw) {
		raw = raw[:limit]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
	}))
	defer server.Close()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host := &pageFetch{
		hosts:   []string{u.Hostname()},
		anyHost: true,
		client: http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	var stderr bytes.Buffer
	r := wazy.NewRuntimeWithConfig(ctx, wazy.NewRuntimeConfig().WithMemoryLimitPages(65536).WithCompilationCache(compiled))
	b, err := bindings.Instantiate(ctx, r, wasm, bindings.Imports{Host: host}, wasip2.With(wasip2.Config{Stdout: os.Stdout, Stderr: &stderr})...)
	if err != nil {
		r.Close(context.Background())
		t.Fatalf("instantiate: %v", err)
	}
	session := &Session{Engine: b.Engine(), instance: b, runtime: r, host: host}
	defer func() { _ = session.Close(context.Background()) }()
	tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatalf("newtab: %v", err)
	}
	if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+"/")); err != nil {
		t.Logf("Goto err: %v", err)
		t.Logf("captured stderr:\n%s", stderr.String())
		return
	}
	if _, err := session.WaitFor(ctx, tab, 50*time.Millisecond); err != nil {
		t.Logf("WaitFor err: %v", err)
	}
	t.Logf("captured stderr:\n%s", stderr.String())
}

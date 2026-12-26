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

// renderHTMLReplay serves body locally and loads it in a fresh engine session.
// It reports whether the engine trapped ("unreachable"/"wasm trap") and any
// other error. A trap kills the session, so every call opens its own.
func renderHTMLReplay(t *testing.T, body []byte, timeout time.Duration) (trapped bool, out string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body)
	}))
	defer server.Close()
	u, perr := url.Parse(server.URL)
	if perr != nil {
		t.Fatal(perr)
	}
	session, err := (browser.Client{AnyHost: true}).Open(ctx, u.Hostname())
	if err != nil {
		return false, "", fmt.Errorf("open: %w", err)
	}
	defer func() { _ = session.Close(context.Background()) }()
	tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		return false, "", fmt.Errorf("newtab: %w", err)
	}
	if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+"/")); err != nil {
		if strings.Contains(err.Error(), "unreachable") || strings.Contains(err.Error(), "wasm trap") {
			return true, "", err
		}
		return false, "", fmt.Errorf("goto: %w", err)
	}
	if _, err := session.WaitFor(ctx, tab, 50*time.Millisecond); err != nil {
		if strings.Contains(err.Error(), "unreachable") || strings.Contains(err.Error(), "wasm trap") {
			return true, "", err
		}
		// Other wait errors (e.g. timeout) are not traps.
		return false, "", fmt.Errorf("wait: %w", err)
	}
	text, err := bindings.Unwrap(tab.Text(ctx))
	if err != nil {
		if strings.Contains(err.Error(), "unreachable") || strings.Contains(err.Error(), "wasm trap") {
			return true, "", err
		}
		return false, "", fmt.Errorf("text: %w", err)
	}
	return false, text, nil
}

// TestSignupTrapBisect serves real byte prefixes of /tmp/signup_engine.html and
// reports which prefix first traps complete-fetch. Sizes come from
// EIDOS_BISECT_SIZES (comma-separated bytes) or the default ladder.
func TestSignupTrapBisect(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	var sizes []int
	if spec := strings.TrimSpace(os.Getenv("EIDOS_BISECT_SIZES")); spec != "" {
		for _, part := range strings.Split(spec, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			n, err := strconv.Atoi(part)
			if err != nil {
				t.Fatalf("bad size %q: %v", part, err)
			}
			sizes = append(sizes, n)
		}
	} else {
		sizes = []int{768 << 10, 896 << 10, 960 << 10, 1024 << 10, len(raw)}
	}
	for _, n := range sizes {
		if n > len(raw) {
			n = len(raw)
		}
		body := raw[:n]
		t.Run(fmt.Sprintf("prefix_%d", n), func(t *testing.T) {
			start := time.Now()
			trapped, text, err := renderHTMLReplay(t, body, 45*time.Second)
			elapsed := time.Since(start).Round(time.Millisecond)
			switch {
			case trapped:
				t.Logf("PREFIX %d TRAP after %s: %v", n, elapsed, err)
			case err != nil:
				t.Logf("PREFIX %d ERROR after %s: %v", n, elapsed, err)
			default:
				t.Logf("PREFIX %d OK after %s (text %d chars)", n, elapsed, len(text))
			}
		})
	}
}

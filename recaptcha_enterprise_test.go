package browser_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

// TestRecaptchaEnterpriseFixture loads a minimal offline page shaped like
// Google's reCAPTCHA Enterprise embed: a hidden anchor iframe plus the
// enterprise script that exposes grecaptcha.enterprise. It asserts the anchor
// script executes in its frame and the grecaptcha/enterprise surface appears;
// it cannot prove Google's server issues a token, which needs the live site.
func testFrames(t *testing.T, ctx context.Context, tab bindings.Tab) []bindings.Frame {
	t.Helper()
	frames, err := bindings.Unwrap(tab.Frames(ctx))
	if err != nil {
		t.Fatalf("frames: %v", err)
	}
	return frames
}

func TestRecaptchaEnterpriseFixture(t *testing.T) {
	requireFull(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const anchorHTML = `<!doctype html><html><body><script>
window.__anchorExecuted = true;
try { window.parent.__anchorParentSeen = true; } catch (_) {}
document.title = 'anchor-ran';
</script></body></html>`

	const enterpriseJS = `window.__enterpriseScriptExecuted = true;
window.grecaptcha = window.grecaptcha || {};
window.grecaptcha.enterprise = {
  ready: function (callback) { if (typeof callback === 'function') callback(); },
  execute: function () { return Promise.resolve('offline-token'); },
  render: function () { return 0; }
};`

	const pageHTML = `<!doctype html><html><head><title>recaptcha fixture</title></head><body>
<iframe id="anchor" src="/recaptcha/enterprise/anchor?k=sitekey"></iframe>
<script src="/recaptcha/enterprise.js"></script>
<p id="probe">loading</p>
</body></html>`

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(pageHTML))
	})
	mux.HandleFunc("/recaptcha/enterprise.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write([]byte(enterpriseJS))
	})
	mux.HandleFunc("/recaptcha/enterprise/anchor", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(anchorHTML))
	})
	server := httptest.NewServer(mux)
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
		t.Fatalf("Goto fixture: %v", err)
	}
	if _, err := session.WaitFor(ctx, tab, 300*time.Millisecond); err != nil {
		t.Fatalf("WaitFor fixture: %v", err)
	}

	var top struct {
		ScriptExecuted bool   `json:"scriptExecuted"`
		Enterprise     bool   `json:"enterprise"`
		Execute        string `json:"execute"`
		ParentSeen     bool   `json:"parentSeen"`
	}
	var anchorFrameID uint64
	haveAnchor := false
	deadline := time.Now().Add(3 * time.Second)
	for {
		raw, err := bindings.Unwrap(tab.EvalBounded(ctx, `JSON.stringify({
			scriptExecuted: window.__enterpriseScriptExecuted === true,
			enterprise: !!(window.grecaptcha && window.grecaptcha.enterprise),
			execute: typeof (window.grecaptcha && window.grecaptcha.enterprise && window.grecaptcha.enterprise.execute),
			parentSeen: window.__anchorParentSeen === true
		})`, 1000))
		if err != nil {
			t.Fatalf("probe top frame: %v", err)
		}
		if err := json.Unmarshal([]byte(raw), &top); err != nil {
			t.Fatalf("probe JSON: %v\n%s", err, raw)
		}
		haveAnchor = false
		for _, frame := range testFrames(t, ctx, tab) {
			if frame.ID != 0 && strings.Contains(frame.URL, "/recaptcha/enterprise/anchor") {
				anchorFrameID = frame.ID
				haveAnchor = true
				break
			}
		}
		if top.Enterprise && top.Execute == "function" && haveAnchor {
			break
		}
		if time.Now().After(deadline) {
			frames := testFrames(t, ctx, tab)
			t.Fatalf("grecaptcha.enterprise surface/iframe did not appear: top=%+v frames=%+v", top, frames)
		}
		_, _ = session.WaitFor(ctx, tab, 100*time.Millisecond)
	}
	if !top.Enterprise || top.Execute != "function" {
		t.Fatalf("enterprise script did not expose grecaptcha.enterprise.execute: %+v", top)
	}
	if !haveAnchor {
		frames := testFrames(t, ctx, tab)
		t.Fatalf("anchor iframe did not register as a child frame: %+v", frames)
	}
	anchorRan := "false"
	anchorDeadline := time.Now().Add(2 * time.Second)
	for {
		raw, err := bindings.Unwrap(tab.EvalBoundedIn(ctx, anchorFrameID, `String(window.__anchorExecuted === true)`, 1000))
		if err != nil {
			t.Fatalf("probe anchor frame: %v", err)
		}
		if raw == "true" {
			anchorRan = raw
			break
		}
		if time.Now().After(anchorDeadline) {
			break
		}
		_, _ = session.WaitFor(ctx, tab, 100*time.Millisecond)
	}
	if anchorRan != "true" {
		t.Fatalf("anchor iframe script did not execute (got %q); top parentSeen=%v", anchorRan, top.ParentSeen)
	}
	token, err := session.Evaluate(ctx, tab, `grecaptcha.enterprise.execute({action: 'signup'})`)
	if err != nil {
		t.Fatalf("grecaptcha.enterprise.execute: %v", err)
	}
	if !strings.Contains(token, "offline-token") {
		t.Fatalf("enterprise execute resolved %q, want offline-token", token)
	}
}

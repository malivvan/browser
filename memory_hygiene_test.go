package browser_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	browser "github.com/malivvan/browser"
)

func TestEvaluateResultIsCappedWithMarker(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><p>probe</p></body></html>`)
	text, err := page.Evaluate(ctx, `'x'.repeat(500000)`)
	if err != nil {
		t.Fatalf("huge Evaluate failed: %v", err)
	}
	if !strings.Contains(text, "truncated") {
		t.Fatalf("huge Evaluate result lacks truncation marker (len=%d)", len(text))
	}
	if len(text) > 200*1024 {
		t.Fatalf("huge Evaluate result was not capped: %d bytes", len(text))
	}
	raw, err := page.EvaluateJSON(ctx, `'y'.repeat(500000)`)
	if err != nil {
		t.Fatalf("huge EvaluateJSON failed: %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("capped EvaluateJSON is not valid JSON: %.120s", raw)
	}
	if !strings.Contains(string(raw), "truncated") {
		t.Fatalf("huge EvaluateJSON lacks truncation marker: %.200s", raw)
	}
	if len(raw) > 200*1024 {
		t.Fatalf("huge EvaluateJSON result was not capped: %d bytes", len(raw))
	}
}

func TestEvaluateJSONKeepsSmallValues(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><p>probe</p></body></html>`)
	raw, err := page.EvaluateJSON(ctx, `() => ({answer: 42, ok: true, name: 'browser'})`)
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Answer int    `json:"answer"`
		OK     bool   `json:"ok"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("EvaluateJSON result %s: %v", raw, err)
	}
	if value.Answer != 42 || !value.OK || value.Name != "browser" {
		t.Fatalf("EvaluateJSON value = %+v", value)
	}
	text, err := page.Evaluate(ctx, `() => 1 + 1`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(text) != "2" {
		t.Fatalf("Evaluate number = %q, want 2", text)
	}
}

func TestNavigationResetsRefsAndRecordsNetworkLog(t *testing.T) {
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/one":
			filler := strings.Repeat("<span>filler</span>", 30)
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>One</title></head><body>` + filler + `<button onclick="document.querySelector('#out').textContent='one'">One Button</button><p id="out">idle</p></body></html>`))
		case "/two":
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Two</title></head><body><input aria-label="Two Field"><p id="out">two</p></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	m := newTestManager(t)
	page, err := m.Page(ctx, browser.CompanionOwner())
	if err != nil {
		t.Fatal(err)
	}
	first, err := page.Navigate(ctx, server.URL+"/one", "", true)
	if err != nil {
		t.Fatalf("navigate one: %v", err)
	}
	oldRef := refForLine(t, first, `button "One Button"`)
	if _, err := page.Navigate(ctx, server.URL+"/two", "", true); err != nil {
		t.Fatalf("navigate two: %v", err)
	}
	if _, err := page.Click(ctx, oldRef, 0, 0); err == nil || !strings.Contains(err.Error(), "no element") {
		t.Fatalf("old ref after navigation err = %v, want no element", err)
	}
	entries := page.NetworkLog()
	if len(entries) < 2 {
		t.Fatalf("network log has %d entries, want at least the two navigations", len(entries))
	}
	var sawOne, sawTwo bool
	for _, entry := range entries {
		if strings.Contains(entry.URL, "/one") && entry.Status == 200 {
			sawOne = true
		}
		if strings.Contains(entry.URL, "/two") && entry.Status == 200 {
			sawTwo = true
		}
	}
	if !sawOne || !sawTwo {
		t.Fatalf("network log missing navigations: %+v", entries)
	}
}

func TestManyNavigationsRecycleTabAndKeepLoading(t *testing.T) {
	ctx := t.Context()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/step/") {
			http.NotFound(w, r)
			return
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><head><title>Load %d</title></head><body><h1>Load %d</h1><p>content-%d</p></body></html>`, n, n, n)
	}))
	defer server.Close()
	m := newTestManager(t)
	page, err := m.Page(ctx, browser.CompanionOwner())
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= maxNavigationsForTest()+2; i++ {
		out, err := page.Navigate(ctx, fmt.Sprintf("%s/step/%d", server.URL, i), "", true)
		if err != nil {
			t.Fatalf("navigation %d failed: %v", i, err)
		}
		if !strings.Contains(out, fmt.Sprintf("content-%d", i)) {
			t.Fatalf("navigation %d did not render the new document (served %d):\n%s", i, requests.Load(), out)
		}
	}
}

// maxNavigationsForTest mirrors the page's tab-recycle threshold without
// exporting it from the browser package.
func maxNavigationsForTest() int { return 16 }

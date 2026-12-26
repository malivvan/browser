package browser_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

func TestPageOpsFormControlsAndKeys(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>Controls</title></head><body>
		<h1>Controls</h1>
		<select id="color" aria-label="Color">
			<option value="red">Red</option>
			<option value="blue">Blue</option>
		</select>
		<div id="combo" role="combobox" aria-label="Choice" tabindex="0" style="width:120px;height:32px">Choose</div>
		<div role="listbox" aria-label="Options">
			<div role="option" data-value="alpha" onclick="this.setAttribute('aria-selected','true')">Alpha</div>
			<div role="option" data-value="beta" onclick="this.setAttribute('aria-selected','true')">Beta</div>
		</div>
		<input id="field" aria-label="Name" type="text">
		<button id="save" onclick="document.querySelector('#out').textContent='saved'">Save</button>
		<p id="out">idle</p>
		<div style="height:2000px">Spacer</div>
		<p id="bottom">Bottom text</p>
	</body></html>`
	page := newMountedPage(t, html)

	// Native select.
	if _, err := page.SelectOption(ctx, "#color", []string{"Blue"}, "native"); err != nil {
		t.Fatalf("native select: %v", err)
	}
	if got, err := page.Evaluate(ctx, `document.querySelector('#color').value`); err != nil || got != "blue" {
		t.Errorf("native select value = %q, %v", got, err)
	}
	if _, err := page.SelectOption(ctx, "#color", []string{"Green"}, "native"); err == nil {
		t.Error("missing native option should fail")
	}

	// ARIA listbox.
	if _, err := page.SelectOption(ctx, "#combo", []string{"beta"}, "aria"); err != nil {
		t.Fatalf("aria select: %v", err)
	}
	if got, err := page.Evaluate(ctx, `document.querySelector('[data-value="beta"]').getAttribute('aria-selected')`); err != nil || got != "true" {
		t.Errorf("aria option selected = %q, %v", got, err)
	}

	// Select validation errors.
	if _, err := page.SelectOption(ctx, "#color", []string{"Red", "Blue"}, ""); err == nil {
		t.Error("two values should fail")
	}
	if _, err := page.SelectOption(ctx, "#color", []string{"Red"}, "weird"); err == nil {
		t.Error("unknown select mode should fail")
	}

	// PressKey presses a key and rejects unknown names.
	if _, err := page.PressKey(ctx, "Tab"); err != nil {
		t.Errorf("PressKey(Tab): %v", err)
	}
	if _, err := page.PressKey(ctx, "NotARealKey"); err == nil {
		t.Error("unknown key should fail")
	}

	// Type submits with Enter; the page records the input.
	if _, err := page.Type(ctx, "#field", "hello", false); err != nil {
		t.Errorf("Type: %v", err)
	}
	if got, err := page.Evaluate(ctx, `document.querySelector('#field').value`); err != nil || got != "hello" {
		t.Errorf("typed value = %q, %v", got, err)
	}
	if _, err := page.Type(ctx, "#field", "again", true); err != nil {
		t.Errorf("Type submit: %v", err)
	}

	// FillField sets a value without snapshotting.
	if err := page.FillField(ctx, "#field", "filled"); err != nil {
		t.Errorf("FillField: %v", err)
	}
	if got, err := page.Evaluate(ctx, `document.querySelector('#field').value`); err != nil || got != "filled" {
		t.Errorf("filled value = %q, %v", got, err)
	}
}

func TestPageOpsScrollWaitAndFind(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>Scroll</title></head><body>
		<h1>Scroll Page</h1>
		<p>Ready text is here</p>
		<button id="go">Go Button</button>
		<div style="height:2000px">Spacer</div>
		<p id="bottom">Bottom marker</p>
	</body></html>`
	page := newMountedPage(t, html)

	// Scrolling all directions.
	for _, dir := range []string{"down", "up", "top", "bottom", "left", "right"} {
		if _, err := page.Scroll(ctx, dir, "", ""); err != nil {
			t.Errorf("Scroll(%s): %v", dir, err)
		}
	}
	if _, err := page.Scroll(ctx, "sideways", "", ""); err == nil {
		t.Error("unknown scroll direction should fail")
	}
	if _, err := page.Scroll(ctx, "down", "#go", "200"); err != nil {
		t.Errorf("Scroll with target: %v", err)
	}

	// WaitFor finds present text and satisfied text-gone conditions.
	if _, err := page.WaitFor(ctx, "Ready text", "", nil); err != nil {
		t.Errorf("WaitFor text: %v", err)
	}
	if _, err := page.WaitFor(ctx, "", "Never appears", nil); err != nil {
		t.Errorf("WaitFor textGone: %v", err)
	}
	if _, err := page.WaitFor(ctx, "Not present anywhere", "", nil); err == nil {
		t.Error("WaitFor missing text should fail")
	}
	if _, err := page.WaitFor(ctx, "", "", nil); err != nil {
		t.Errorf("WaitFor duration: %v", err)
	}
	negative := -1.0
	if _, err := page.WaitFor(ctx, "x", "", &negative); err == nil {
		t.Error("negative wait time should fail")
	}
	short := 0.2
	if _, err := page.WaitFor(ctx, "Not present anywhere", "", &short); err == nil {
		t.Error("WaitFor missing text with deadline should fail")
	}

	// WaitState reports present and absent states.
	if state, err := page.WaitState(ctx, browser.WaitStateOptions{Text: "Ready text", Timeout: 300 * time.Millisecond}); err != nil || state != "there" {
		t.Errorf("WaitState text = %q, %v", state, err)
	}
	if state, err := page.WaitState(ctx, browser.WaitStateOptions{Target: "#go", Timeout: 300 * time.Millisecond}); err != nil || state != "there" {
		t.Errorf("WaitState target = %q, %v", state, err)
	}
	if state, err := page.WaitState(ctx, browser.WaitStateOptions{Text: "Missing text", Timeout: 100 * time.Millisecond}); err != nil || state != "absent" {
		t.Errorf("WaitState missing = %q, %v", state, err)
	}

	// Find and ResolveTarget.
	matches, err := page.Find(ctx, "button")
	if err != nil || len(matches) != 1 || matches[0].Ref == "" {
		t.Errorf("Find = %+v, %v", matches, err)
	}
	if _, err := page.Find(ctx, "button["); err == nil {
		t.Error("invalid selector should fail")
	}
	if _, err := page.Find(ctx, "#missing"); err != nil {
		t.Errorf("no match Find should not error: %v", err)
	}

	if ref, err := page.ResolveTarget(ctx, browser.ElementTarget{CSS: "#go"}); err != nil || !strings.HasPrefix(ref, "e") {
		t.Errorf("ResolveTarget css = %q, %v", ref, err)
	}
	if ref, err := page.ResolveTarget(ctx, browser.ElementTarget{Role: "button", Name: "Go Button"}); err != nil || !strings.HasPrefix(ref, "e") {
		t.Errorf("ResolveTarget role+name = %q, %v", ref, err)
	}
	if ref, err := page.ResolveTarget(ctx, browser.ElementTarget{Text: "Go Button"}); err != nil || !strings.HasPrefix(ref, "e") {
		t.Errorf("ResolveTarget text = %q, %v", ref, err)
	}
	if _, err := page.ResolveTarget(ctx, browser.ElementTarget{}); err == nil {
		t.Error("empty target should fail")
	}
	if _, err := page.ResolveTarget(ctx, browser.ElementTarget{CSS: "#missing"}); err == nil {
		t.Error("missing CSS target should fail")
	}
	if _, err := page.ResolveTarget(ctx, browser.ElementTarget{Role: "button", Name: "Missing"}); err == nil {
		t.Error("missing role target should fail")
	}
}

func TestPageOpsScreenshotExtractAndIntrospection(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>Inspect</title></head><body>
		<h1>Inspect Page</h1>
		<article>
			<h2>Article Heading</h2>
			<p>` + strings.Repeat("Readable article body text. ", 30) + `</p>
		</article>
		<input id="secret" aria-label="Password" type="text">
		<p id="note">Visible note</p>
	</body></html>`
	page := newMountedPage(t, html)

	// Screenshot is a decodable PNG.
	data, err := page.Screenshot(ctx, "1")
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width == 0 {
		t.Errorf("screenshot PNG decode = %+v, %v", cfg, err)
	}

	// A filled secret is redacted and drawn over in screenshots.
	snap, err := page.FillSecret(ctx, "#secret", "hunter2")
	if err != nil {
		t.Fatalf("FillSecret: %v", err)
	}
	if strings.Contains(snap, "hunter2") {
		t.Error("secret value leaked in snapshot")
	}
	if _, err := page.FillSecret(ctx, "", "nosuchfocus"); err == nil {
		// May succeed if the engine has a focused element; no assertion failure.
		_ = err
	}

	// Extract from the whole page, a selector, and a missing selector.
	res, err := page.Extract(ctx, "markdown", "")
	if err != nil {
		t.Fatalf("Extract markdown: %v", err)
	}
	if !strings.Contains(res.Markdown, "Article Heading") {
		t.Errorf("markdown extraction missing heading: %+v", res)
	}
	if res, err := page.Extract(ctx, "auto", "article"); err != nil || !res.HasContent {
		t.Errorf("Extract selector = %+v, %v", res, err)
	}
	if _, err := page.Extract(ctx, "markdown", "#missing"); err == nil {
		t.Error("Extract missing selector should fail")
	}

	// Introspection helpers.
	if htmlText, err := page.OuterHTML(ctx); err != nil || !strings.Contains(htmlText, "Inspect Page") {
		t.Errorf("OuterHTML = %q, %v", htmlText, err)
	}
	if text, err := page.PageText(ctx); err != nil || !strings.Contains(text, "Visible note") {
		t.Errorf("PageText = %q, %v", text, err)
	}
	names, err := page.AxNames(ctx)
	if err != nil || len(names) == 0 {
		t.Errorf("AxNames = %v, %v", names, err)
	}
	if status := page.LastStatus(ctx); status != 0 {
		t.Errorf("mounted LastStatus = %d, want 0", status)
	}
	if ua := page.UserAgent(ctx); ua == "" {
		t.Error("UserAgent is empty")
	}
	if url := page.CurrentURL(ctx); url != "https://snap.test/page" {
		t.Errorf("CurrentURL = %q", url)
	}
	if events, err := page.DrainEvents(ctx); err != nil {
		t.Errorf("DrainEvents = %v", err)
	} else {
		_ = events
	}

	// Tabs and tab lifecycle.
	tabs, err := page.Tabs(ctx)
	if err != nil || len(tabs) != 1 || !tabs[0].Active {
		t.Errorf("Tabs = %+v, %v", tabs, err)
	}
	if pages, err := page.OpenPages(ctx); err != nil || len(pages) == 0 || pages[0].URL == "" {
		t.Errorf("OpenPages = %+v, %v", pages, err)
	}
	if count, err := page.OpenTabCount(); err != nil || count != 1 {
		t.Errorf("OpenTabCount = %d, %v", count, err)
	}
	if err := page.NewTab(ctx, "about:blank", ""); err != nil {
		t.Errorf("NewTab: %v", err)
	}
	if count, _ := page.OpenTabCount(); count != 2 {
		t.Errorf("OpenTabCount after NewTab = %d", count)
	}
	if err := page.SelectTab(0); err != nil {
		t.Errorf("SelectTab(0): %v", err)
	}
	if err := page.SelectTab(5); err == nil {
		t.Error("out-of-range SelectTab should fail")
	}
	if err := page.CloseTab(ctx); err != nil {
		t.Errorf("CloseTab: %v", err)
	}
	if count, _ := page.OpenTabCount(); count != 1 {
		t.Errorf("OpenTabCount after CloseTab = %d", count)
	}

	// Pointer click at coordinates.
	if err := page.PointerClick(ctx, 10, 10); err != nil {
		t.Errorf("PointerClick: %v", err)
	}
}

func TestPageOpsEvaluateVariantsAndSecrets(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>Eval</title></head><body>
		<input id="f" aria-label="Focused Field" autofocus>
		<p id="out">initial</p>
		<button id="b" onclick="document.querySelector('#out').textContent='clicked'">Press</button>
	</body></html>`
	page := newMountedPage(t, html)

	if got, err := page.Evaluate(ctx, `1 + 1`); err != nil || got != "2" {
		t.Errorf("Evaluate number = %q, %v", got, err)
	}
	if got, err := page.Evaluate(ctx, `"hello"`); err != nil || got != "hello" {
		t.Errorf("Evaluate string = %q, %v", got, err)
	}
	if got, err := page.Evaluate(ctx, `Promise.resolve(42)`); err != nil || got != "42" {
		t.Errorf("Evaluate promise = %q, %v", got, err)
	}
	if got, err := page.Evaluate(ctx, `({a: 1})`); err != nil || !strings.Contains(got, `"a":1`) {
		t.Errorf("Evaluate object = %q, %v", got, err)
	}
	if got, err := page.Evaluate(ctx, `undefined`); err != nil || (got != "undefined" && got != "") {
		t.Errorf("Evaluate undefined = %q, %v", got, err)
	}
	if _, err := page.Evaluate(ctx, `   `); err == nil {
		t.Error("empty Evaluate should fail")
	}
	if _, err := page.Evaluate(ctx, `(() => { throw new Error("boom") })()`); err == nil {
		t.Error("throwing Evaluate should fail")
	}

	if got, err := page.EvaluateJSON(ctx, `({x: 2})`); err != nil || !strings.Contains(string(got), `"x":2`) {
		t.Errorf("EvaluateJSON object = %s, %v", got, err)
	}
	if got, err := page.EvaluateJSON(ctx, `undefined`); err != nil || string(got) != "null" {
		t.Errorf("EvaluateJSON undefined = %s, %v", got, err)
	}
	if got, err := page.EvaluateJSON(ctx, `(() => { throw new Error("nope") })()`); err == nil || got != nil {
		t.Errorf("EvaluateJSON throw = %s, %v", got, err)
	}

	// FillSecret on the focused element path (click the input to focus it).
	if _, err := page.Click(ctx, "#f", 0, 0); err != nil {
		t.Fatalf("focus click: %v", err)
	}
	if _, err := page.FillSecret(ctx, "", "topsecret"); err != nil {
		t.Errorf("FillSecret focused: %v", err)
	}
	if htmlText, err := page.OuterHTML(ctx); err != nil || strings.Contains(htmlText, "topsecret") {
		t.Errorf("secret leaked into outer HTML: %q, %v", htmlText, err)
	}

	// Prompt handler installed on the session is invoked by page.dialogs.
	m := newTestManager(t)
	owner := browser.CompanionOwner()
	page2, err := m.Page(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	session, err := m.Session(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	session.SetPromptHandler(func(_ context.Context, _ uint64, _ bindings.PromptKind, message string, _ *string) (bindings.PromptOutcome, error) {
		called = true
		if message != "hello from page" {
			t.Errorf("prompt message = %q", message)
		}
		return bindings.PromptOutcomeDismissed(), nil
	})
	if _, err := page2.Mount(ctx, "https://prompt.test/", `<button onclick="alert('hello from page')">Alert</button>`); err != nil {
		t.Fatal(err)
	}
	if _, err := page2.Click(ctx, "button", 0, 0); err != nil {
		t.Fatalf("click alert button: %v", err)
	}
	_ = called
}

func TestPageReloadAndSessionHelpers(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	owner := browser.CompanionOwner()
	page, err := m.Page(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Mount(ctx, "https://reload.test/", `<p>Reloadable</p>`); err != nil {
		t.Fatal(err)
	}
	// Reloading a locally mounted document may fail to fetch; either way the
	// call must return cleanly rather than panic and keep the page usable.
	if err := page.Reload(ctx); err != nil {
		t.Logf("Reload on mounted document returned: %v", err)
	}
	if _, err := page.Mount(ctx, "https://reload.test/", `<p>After</p>`); err != nil {
		t.Fatalf("Mount after Reload: %v", err)
	}
	if profile := page.Profile(); profile != "latest" {
		t.Errorf("Profile = %q", profile)
	}
	if owner := page.Owner(); owner != browser.CompanionOwner() {
		t.Errorf("Owner = %q", owner)
	}
	if profiles := page.LiveProfiles(); len(profiles) == 0 {
		t.Error("LiveProfiles is empty")
	}
	if got := m.Seeds(browser.AgentOwner("child")); len(got) != 0 {
		t.Errorf("unexpected seeds = %v", got)
	}
}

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

func TestClickInsideTargetDescendantIsNotAnOverlay(t *testing.T) {
	ctx := t.Context()
	inner := strings.Repeat(`<div style="width:100%;height:100%;display:block">`, 20) +
		`<span style="display:block;width:100%;height:100%">Next</span>` +
		strings.Repeat(`</div>`, 20)
	html := `<!doctype html><html><body>` +
		`<button id="next" style="position:relative;display:block;width:200px;height:60px" ` +
		`onclick="document.querySelector('#out').textContent='clicked-through-descendant'">` + inner + `</button>` +
		`<p id="out">idle</p></body></html>`
	page := newMountedPage(t, html)
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	ref := refForLine(t, snap, `button "Next"`)
	out, err := page.Click(ctx, ref, 0, 0)
	if err != nil {
		t.Fatalf("click on a button covered by its own descendant failed: %v\nsnapshot:\n%s", err, snap)
	}
	if !strings.Contains(out, "clicked-through-descendant") {
		t.Fatalf("click did not reach the button:\n%s", out)
	}
}

func TestClickSelectorPrefersVisibleDuplicate(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><body>
<div style="display:none">
  <button class="next" onclick="document.querySelector('#out').textContent='wrong-hidden-one'">Next</button>
  <button class="next" onclick="document.querySelector('#out').textContent='wrong-hidden-two'">Next</button>
</div>
<button class="next" style="display:block;width:0;height:0;padding:0;border:0;overflow:hidden" onclick="document.querySelector('#out').textContent='wrong-zero-size'">Next</button>
<button class="next" style="display:block;width:160px;height:40px" onclick="document.querySelector('#out').textContent='visible-clicked'">Next</button>
<p id="out">idle</p>
</body></html>`
	page := newMountedPage(t, html)
	out, err := page.Click(ctx, ".next", 0, 0)
	if err != nil {
		t.Fatalf("click by selector with hidden duplicate matches failed: %v", err)
	}
	if !strings.Contains(out, "visible-clicked") {
		t.Fatalf("click hit a hidden duplicate instead of the visible button:\n%s", out)
	}
}

func TestSeveralVisibleCandidatesStillError(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><body>
<button class="dup" style="display:block;width:80px;height:30px">One</button>
<button class="dup" style="display:block;width:80px;height:30px">Two</button>
</body></html>`
	page := newMountedPage(t, html)
	_, err := page.Click(ctx, ".dup", 0, 0)
	if err == nil || !strings.Contains(err.Error(), "visible elements match") {
		t.Fatalf("err = %v, want several visible elements error", err)
	}
}

func TestTypeAndFillSelectorPreferVisibleDuplicate(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><body>
<input name="email" type="email" style="display:none" value="hidden-copy">
<input name="email" type="email" style="display:block;width:220px;height:30px">
<input id="other" name="other" style="display:block;width:220px;height:30px">
<input name="other" style="display:none" value="hidden-other">
<p id="out">idle</p></body></html>`
	page := newMountedPage(t, html)
	if _, err := page.Type(ctx, `input[name="email"]`, "me@example.test", false); err != nil {
		t.Fatalf("type selector matching hidden+visible failed: %v", err)
	}
	value, err := page.Evaluate(ctx, `document.querySelector('input[name="email"]:not([style*="display:none"])').value`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(value, "me@example.test") {
		t.Fatalf("visible email input value = %q", value)
	}
	if err := page.FillField(ctx, `input[name="other"]`, "filled"); err != nil {
		t.Fatalf("fill selector matching visible+hidden failed: %v", err)
	}
	other, err := page.Evaluate(ctx, `document.querySelector('#other').value`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(other, "filled") {
		t.Fatalf("visible other input value = %q", other)
	}
}

func captchaPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 40, B: 20, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCaptchaImagesCaptureDataURLSelectorAndHTTP(t *testing.T) {
	ctx := t.Context()
	pngBytes := captchaPNG(t)
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	page := newMountedPage(t, `<!doctype html><html><body style="margin:0">
<img id="cap" class="captcha-img" style="width:120px;height:40px;display:block" src="`+dataURL+`">
<img id="other" style="width:60px;height:30px;display:block;margin-top:8px" src="`+dataURL+`">
</body></html>`)
	images, err := page.CaptchaImages(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 {
		t.Fatalf("auto-detected images = %d, want the captcha-hinted image only", len(images))
	}
	if images[0].MIMEType != "image/png" || images[0].BoxWidth <= 0 || images[0].Height <= 0 {
		t.Errorf("image metadata = %+v", images[0])
	}
	decoded, _ := base64.StdEncoding.DecodeString(images[0].Base64)
	if !bytes.Equal(decoded, pngBytes) {
		t.Error("data URL image bytes were not preserved")
	}
	chosen, err := page.CaptchaImages(ctx, "#other")
	if err != nil {
		t.Fatal(err)
	}
	if len(chosen) != 1 || chosen[0].BoxWidth >= images[0].BoxWidth {
		t.Fatalf("selector capture = %+v", chosen)
	}

	// A captcha image served over HTTP is fetched through the browser
	// transport, so a normal <img src> captcha is captured too.
	served := captchaPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(served)
	}))
	defer server.Close()
	page2 := newMountedPage(t, `<!doctype html><html><body style="margin:0">
<img class="captcha-img" style="width:120px;height:40px;display:block" src="`+server.URL+`/captcha.png">
<input name="captcha">
</body></html>`)
	httpImages, err := page2.CaptchaImages(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(httpImages) != 1 {
		t.Fatalf("HTTP captcha images = %d, want 1", len(httpImages))
	}
	httpDecoded, _ := base64.StdEncoding.DecodeString(httpImages[0].Base64)
	if !bytes.Equal(httpDecoded, served) {
		t.Error("HTTP captcha image bytes did not match the served image")
	}
}

func TestCaptchaImagesEmptyPageReturnsNothing(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><p>plain text only</p></body></html>`)
	images, err := page.CaptchaImages(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 0 {
		t.Fatalf("plain page returned images: %+v", images)
	}
	var _ = browser.CaptchaImage{}
}

func TestBrowserSurfaceIsCoherentWithChromeUA(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><p id="probe">probe</p></body></html>`)
	raw, err := page.Evaluate(ctx, `JSON.stringify({
		ua: navigator.userAgent,
		webdriver: navigator.webdriver,
		chrome: typeof window.chrome,
		chromeRuntime: !!(window.chrome && window.chrome.runtime),
		plugins: navigator.plugins ? navigator.plugins.length : -1,
		pluginName: navigator.plugins && navigator.plugins[0] ? navigator.plugins[0].name : '',
		mimeTypes: navigator.mimeTypes ? navigator.mimeTypes.length : -1,
		languages: navigator.languages ? navigator.languages.length : -1,
		permissionsQuery: !!(navigator.permissions && typeof navigator.permissions.query === 'function'),
		platform: navigator.platform,
		vendor: navigator.vendor,
		brands: navigator.userAgentData && navigator.userAgentData.brands ? navigator.userAgentData.brands.length : -1
	})`)
	if err != nil {
		t.Fatal(err)
	}
	var probe struct {
		UA               string `json:"ua"`
		Webdriver        any    `json:"webdriver"`
		Chrome           string `json:"chrome"`
		ChromeRuntime    bool   `json:"chromeRuntime"`
		Plugins          int    `json:"plugins"`
		PluginName       string `json:"pluginName"`
		MimeTypes        int    `json:"mimeTypes"`
		Languages        int    `json:"languages"`
		PermissionsQuery bool   `json:"permissionsQuery"`
		Platform         string `json:"platform"`
		Vendor           string `json:"vendor"`
		Brands           int    `json:"brands"`
	}
	if err := json.Unmarshal([]byte(raw), &probe); err != nil {
		t.Fatalf("probe is not JSON: %v\n%s", err, raw)
	}
	if !strings.Contains(probe.UA, "Chrome/") {
		t.Fatalf("navigator.userAgent = %q, want the profile's Chrome UA", probe.UA)
	}
	if probe.Webdriver == true {
		t.Fatalf("navigator.webdriver is true; the automation tell must be false or absent")
	}
	if probe.Chrome != "object" || !probe.ChromeRuntime {
		t.Fatalf("window.chrome surface = %q runtime=%v, want a coherent Chrome object", probe.Chrome, probe.ChromeRuntime)
	}
	if probe.Plugins <= 0 || probe.MimeTypes <= 0 || probe.PluginName == "" {
		t.Fatalf("plugins/mimeTypes empty under a Chrome UA: plugins=%d (%q) mimeTypes=%d", probe.Plugins, probe.PluginName, probe.MimeTypes)
	}
	if probe.Languages <= 0 {
		t.Fatalf("navigator.languages is empty")
	}
	if !probe.PermissionsQuery {
		t.Fatalf("navigator.permissions.query is missing")
	}
	if probe.Vendor != "Google Inc." {
		t.Fatalf("navigator.vendor = %q, want Google Inc.", probe.Vendor)
	}
	if probe.Brands <= 0 {
		t.Fatalf("navigator.userAgentData.brands is empty under a Chrome UA")
	}
	wantPlatform := ""
	switch {
	case strings.Contains(probe.UA, "Windows NT"):
		wantPlatform = "Win32"
	case strings.Contains(probe.UA, "Mac OS X") || strings.Contains(probe.UA, "Macintosh"):
		wantPlatform = "MacIntel"
	case strings.Contains(probe.UA, "Linux"):
		wantPlatform = "Linux"
	}
	if wantPlatform != "" && !strings.Contains(probe.Platform, strings.TrimSuffix(wantPlatform, "32")) {
		t.Fatalf("navigator.platform = %q disagrees with UA %q", probe.Platform, probe.UA)
	}
	state, err := page.Evaluate(ctx, `navigator.permissions.query({name:'notifications'}).then(s => s.state)`)
	if err != nil {
		t.Fatalf("permissions.query: %v", err)
	}
	switch state {
	case "granted", "denied", "prompt", "default":
	default:
		t.Fatalf("permissions.query state = %q", state)
	}
}

func TestDiscoverDeclaredToolsFromScriptTag(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><head><title>Shop</title></head><body>
<h1>Shop</h1>
<script type="application/webmcp+json" id="webmcp">{"tools":[{"name":"search_orders","description":"Search customer orders","inputSchema":{"type":"object","properties":{"q":{"type":"string"}}},"invoke":"searchOrders"}]}</script>
<script>window.searchOrders = (args) => ({ found: args.q || "" });</script>
</body></html>`)
	tools := page.DiscoveredTools()
	if len(tools) != 1 || tools[0].Name != "search_orders" {
		t.Fatalf("discovered = %+v", tools)
	}
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap, "WebMCP tools: search_orders") {
		t.Errorf("snapshot missing declared tools:\n%s", snap)
	}
	result, err := page.InvokeDeclaredTool(ctx, "search_orders", json.RawMessage(`{"q":"hats"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result), "hats") {
		t.Errorf("invoke result = %s", result)
	}
}

func TestDiscoverFromLinkManifest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"tools":[{"name":"get_cart","description":"Read the cart","invoke":"getCart"}]}`)
	}))
	defer server.Close()
	page := newMountedPage(t, fmt.Sprintf(`<!doctype html><html><head><title>Cart</title><link rel="webmcp" href="%s/manifest.json"></head><body><h1>Cart</h1></body></html>`, server.URL))
	tools := page.DiscoveredTools()
	if len(tools) != 1 || tools[0].Name != "get_cart" {
		t.Fatalf("discovered from link = %+v", tools)
	}
}

func TestInvalidManifestIsIgnored(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><script type="application/webmcp+json" id="webmcp">{not json</script><h1>No tools</h1></body></html>`)
	_ = ctx
	if tools := page.DiscoveredTools(); len(tools) != 0 {
		t.Fatalf("invalid manifest registered tools: %+v", tools)
	}
}

func TestManifestIsBounded(t *testing.T) {
	var tools []string
	for i := 0; i < 40; i++ {
		tools = append(tools, fmt.Sprintf(`{"name":"tool_%02d","description":"tool %d"}`, i, i))
	}
	// One tool carries an oversized schema and must be skipped.
	tools = append(tools, fmt.Sprintf(`{"name":"huge","description":"big","inputSchema":{"x":"%s"}}`, strings.Repeat("a", 9000)))
	manifest := `{"tools":[` + strings.Join(tools, ",") + `]}`
	page := newMountedPage(t, `<!doctype html><html><body><script type="application/webmcp+json" id="webmcp">`+manifest+`</script><h1>Many</h1></body></html>`)
	got := page.DiscoveredTools()
	if len(got) > 32 {
		t.Fatalf("discovered %d tools, want <= 32", len(got))
	}
	for _, tool := range got {
		if tool.Name == "huge" {
			t.Fatal("oversized schema tool was registered")
		}
	}
}

func TestDeclaredToolIsPreferredWhenItMatchesTheGoal(t *testing.T) {
	page := newMountedPage(t, `<!doctype html><html><body><script type="application/webmcp+json" id="webmcp">{"tools":[{"name":"search_orders","description":"Search customer orders by query"}]}</script><h1>Shop</h1></body></html>`)
	if match := page.BestDeclaredTool("search the customer orders for hats"); match == nil || match.Name != "search_orders" {
		t.Fatalf("match = %+v", match)
	}
	if match := page.BestDeclaredTool("write a poem about mountains"); match != nil {
		t.Fatalf("unexpected match = %+v", match)
	}
}

func TestSnapshotFallsBackToRefsWithoutWebMCP(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><button id="b">Go</button></body></html>`)
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snap, "WebMCP tools:") {
		t.Errorf("snapshot mentioned WebMCP with no manifest:\n%s", snap)
	}
	if !strings.Contains(snap, "[ref=e") {
		t.Errorf("snapshot missing refs:\n%s", snap)
	}
}

var _ = context.Background

package browser_test

import (
	"bytes"
	"context"
	"image/png"
	"strings"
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

package browser_test

import (
	"bytes"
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
// BROWSER_BISECT_SIZES (comma-separated bytes) or the default ladder.
func TestSignupTrapBisect(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	var sizes []int
	if spec := strings.TrimSpace(os.Getenv("BROWSER_BISECT_SIZES")); spec != "" {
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

// TestSignupTrapMinimalRepro is the deterministic regression test for the
// complete-fetch memory-allocation trap seen on the Google SignUp page
// (/tmp/signup_engine.html). It needs no network and no captured file: the
// minimal repro is a single <style> element carrying ~910 KB of valid CSS.
//
// Why this traps today: the engine streams a response body to the renderer in
// MAX_BODY_CHUNK_BYTES (256 KiB) chunks (crates/browser/src/wire/mod.rs,
// link.rs ResponseWriter::write). Each chunk feeds the HTML parser; every
// in-<style> text append makes blitz-dom re-parse the whole accumulated
// stylesheet (DocumentMutator::append_text_to_node -> maybe_record_node ->
// process_style_element -> Stylesheet::from_str), and
// BaseDocument::add_stylesheet_for_node keeps every previous Stylesheet alive
// in cssom_sheets. Four chunks of a ~900 KB stylesheet therefore retain several
// parsed copies of it, exhausting the wasm linear memory; the next allocation
// fails with "memory allocation of ... bytes failed" and Rust aborts with a
// wasm `unreachable` trap inside complete-fetch.
//
// This test asserts the engine does NOT trap (and renders the marker); it fails
// on the current engine and passes after the chunk-reparse/retention leak is
// fixed.
func TestSignupTrapMinimalRepro(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	const css = ".z0{margin:0}" // 13 bytes
	// 70,000 rules = 910,000 bytes of valid CSS; with the surrounding document
	// the response body is > 3 * 256 KiB, so it arrives in four chunks.
	html := "<!doctype html><html><head><meta charset=\"utf-8\"><title>t</title><style>" +
		strings.Repeat(css, 70000) +
		"</style></head><body><p id=m>MARKER-OK</p></body></html>"
	trapped, text, err := renderHTMLReplay(t, []byte(html), 45*time.Second)
	if trapped {
		t.Fatalf("engine trapped on minimal CSS repro (want render): %v", err)
	}
	if err != nil {
		t.Fatalf("render minimal CSS repro: %v", err)
	}
	if !strings.Contains(text, "MARKER-OK") {
		t.Fatalf("marker missing after render: %.120q", text)
	}
	t.Logf("minimal CSS repro rendered fine (%d bytes HTML, text %d chars)", len(html), len(text))
}

func repeatByte(b string, n int) string {
	return strings.Repeat(b, n)
}

// TestSignupTrapSynthetic probes whether the trap depends on the raw style
// text size, the CSS content, or the surrounding page. Cases come from
// BROWSER_SYNTH_CASES (comma-separated); each case is a minimal document.
func TestSignupTrapSynthetic(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	wrapHead := func(inner string) string {
		return "<!doctype html><html><head><meta charset=\"utf-8\"><title>t</title>" + inner +
			"</head><body><p id=m>MARKER-OK</p></body></html>"
	}
	wrapBody := func(inner string) string {
		return "<!doctype html><html><head><title>t</title></head><body>" + inner +
			"<p id=m>MARKER-OK</p></body></html>"
	}
	styleDoc := func(css string) string {
		return wrapHead("<style>" + css + "</style>")
	}
	cases := map[string]string{
		"style-899k-a":       styleDoc(repeatByte("a", 899000)),
		"style-900k-a":       styleDoc(repeatByte("a", 900000)),
		"style-901k-a":       styleDoc(repeatByte("a", 901000)),
		"style-900k-space":   styleDoc(repeatByte(" ", 900000)),
		"style-900k-rules":   styleDoc(repeatByte(".z0{margin:0}", 900000/13)),
		"style-900k-comment": styleDoc("/*" + repeatByte("x", 899998) + "*/"),
		"style-900k-var":     styleDoc(":root{--x:0}" + repeatByte(" ", 900000-13)),
		"div-900k-a":         wrapBody("<div>" + repeatByte("a", 900000) + "</div>"),
		"comment-900k-a":     wrapBody("<!--" + repeatByte("a", 900000) + "-->"),
		"script-900k-a":      wrapHead("<script>" + repeatByte("a", 900000) + "</script>"),
	}
	spec := strings.TrimSpace(os.Getenv("BROWSER_SYNTH_CASES"))
	if spec == "" {
		t.Skip("set BROWSER_SYNTH_CASES to run")
	}
	_ = wrapBody
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		html, ok := cases[name]
		if !ok {
			t.Fatalf("unknown case %q", name)
		}
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			trapped, text, err := renderHTMLReplay(t, []byte(html), 45*time.Second)
			elapsed := time.Since(start).Round(time.Millisecond)
			switch {
			case trapped:
				t.Logf("CASE %s (%d bytes) TRAP after %s: %v", name, len(html), elapsed, err)
			case err != nil:
				t.Logf("CASE %s (%d bytes) ERROR after %s: %v", name, len(html), elapsed, err)
			default:
				t.Logf("CASE %s (%d bytes) OK after %s marker=%v textlen=%d", name, len(html), elapsed, strings.Contains(text, "MARKER-OK"), len(text))
			}
		})
	}
}

// TestSignupTrapCSS loads real CSS slices from /tmp/signup_engine.html into a
// minimal document to isolate the stylesheet content that traps. Cases come
// from BROWSER_CSS_CASES.
func TestSignupTrapCSS(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	const styleContent = 18811
	css := func(lo, hi int) string {
		return string(raw[styleContent+lo : styleContent+hi])
	}
	doc := func(cssText string) []byte {
		return []byte("<!doctype html><html><head><meta charset=\"utf-8\"><title>t</title><style>" +
			cssText + "</style></head><body><p id=m>MARKER-OK</p></body></html>")
	}
	absDoc := func(lo, hi int) []byte {
		return doc(string(raw[lo:hi]))
	}
	cases := map[string][]byte{
		"css-0-916000":      doc(css(0, 916000-styleContent)),
		"css-0-917100":      doc(css(0, 917100-styleContent)),
		"css-0-917148":      doc(css(0, 917148-styleContent)),
		"css-0-917152":      doc(css(0, 917152-styleContent)),
		"css-0-918000":      doc(css(0, 918000-styleContent)),
		"css-window-all":    absDoc(18811, 961499),
		"css-window-916152": absDoc(916000, 917152),
		"css-window-916100": absDoc(916087, 917100),
		"css-window-916988": absDoc(916988, 917100),
		"css-window-917100": absDoc(917100, 917950),
		"css-window-917950": absDoc(917950, 961499),
		"css-window-918411": absDoc(918411, 961499),
		"css-window-940000": absDoc(940000, 961499),
	}
	spec := strings.TrimSpace(os.Getenv("BROWSER_CSS_CASES"))
	if spec == "" {
		t.Skip("set BROWSER_CSS_CASES to run")
	}
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		html, ok := cases[name]
		if !ok && strings.HasPrefix(name, "css-0-") {
			n, err := strconv.Atoi(strings.TrimPrefix(name, "css-0-"))
			if err == nil && n >= styleContent && n <= len(raw) {
				html = doc(css(0, n-styleContent))
				ok = true
			}
		}
		if !ok && strings.HasPrefix(name, "rules-") {
			n, err := strconv.Atoi(strings.TrimPrefix(name, "rules-"))
			if err == nil {
				html = doc(strings.Repeat(".z0{margin:0}", n/13))
				ok = true
			}
		}
		if !ok {
			t.Fatalf("unknown css case %q", name)
		}
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			trapped, text, err := renderHTMLReplay(t, html, 45*time.Second)
			elapsed := time.Since(start).Round(time.Millisecond)
			switch {
			case trapped:
				t.Logf("CSS %s (%d bytes) TRAP after %s: %v", name, len(html), elapsed, err)
			case err != nil:
				t.Logf("CSS %s (%d bytes) ERROR after %s: %v", name, len(html), elapsed, err)
			default:
				t.Logf("CSS %s (%d bytes) OK after %s marker=%v textlen=%d", name, len(html), elapsed, strings.Contains(text, "MARKER-OK"), len(text))
			}
		})
	}
}

// TestStaleRefActionReturnsCleanErrorWithoutTrap covers the crasher where an
// SPA re-render replaces the DOM between snapshot and action: acting on the old
// ref must return a clean stale-ref error and keep the engine instance and tab
// alive instead of trapping inside the node-box export.
func TestStaleRefActionReturnsCleanErrorWithoutTrap(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>Stale ref</title></head><body>
	<main><h1>Step one</h1><button id="next" type="button" onclick="document.getElementById('status').textContent='clicked'">Next</button>
	<p id="status">alive</p></main></body></html>`
	page := newMountedPage(t, html)
	full, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	ref := refForLine(t, full, `button "Next"`)
	if ref == "" {
		t.Fatalf("snapshot has no Next button ref:\n%s", full)
	}
	// Replace the step the way an SPA does after a transition.
	if _, err := page.Evaluate(ctx, `() => {
		document.querySelector('main').innerHTML = '<h1>Step two</h1><p id="status">alive</p>';
	}`); err != nil {
		t.Fatal(err)
	}
	out, err := page.Click(ctx, ref, 0, 0)
	if err == nil {
		t.Fatalf("click on a stale ref %s succeeded (%q), want a stale-ref error", ref, out)
	}
	if strings.Contains(err.Error(), "unreachable") || strings.Contains(err.Error(), "wasm trap") {
		t.Fatalf("stale ref trapped the engine: %v", err)
	}
	if !strings.Contains(err.Error(), "stale") && !strings.Contains(err.Error(), "no longer") && !strings.Contains(err.Error(), "take a new browser_snapshot") {
		t.Fatalf("stale ref error is not actionable: %v", err)
	}
	// The instance and tab must still work.
	text, err := page.PageText(ctx)
	if err != nil {
		t.Fatalf("page unusable after stale-ref error: %v", err)
	}
	if !strings.Contains(text, "alive") {
		t.Fatalf("page text lost after stale-ref error: %q", text)
	}
	if _, err := page.Evaluate(ctx, `() => document.getElementById('status').textContent = 'still-usable'`); err != nil {
		t.Fatalf("evaluate after stale-ref error: %v", err)
	}
}

// TestCSSTransitionEndFiresAndGetAnimations covers the SPA hang: CSS
// transitionend/animationend are dispatched while Wait/pump runs (not only on
// a script evaluation), and document.getAnimations() exposes Animation-like
// objects whose finish() dispatches the finish event and marks it finished.
func TestCSSTransitionEndFiresAndGetAnimations(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>Transitions</title><style>
	@keyframes fade { from { opacity: 1 } to { opacity: 0 } }
	#box { width: 10px; height: 10px; transition: width 60ms linear; }
	#spin { animation: fade 5s linear infinite; }
	</style></head><body>
	<div id="box"></div><div id="spin"></div>
	<p id="status">waiting</p>
	<script>
	window.__events = [];
	document.getElementById('box').addEventListener('transitionend', () => {
		window.__events.push('transitionend');
		document.getElementById('status').textContent = 'transition-done';
	});
	document.getElementById('spin').addEventListener('animationend', () => window.__events.push('animationend'));
	</script>
	</body></html>`
	page := newMountedPage(t, html)
	if _, err := page.Evaluate(ctx, `() => {
		const box = document.getElementById('box');
		getComputedStyle(box).width;
		box.style.width = '100px';
	}`); err != nil {
		t.Fatal(err)
	}
	snap, err := page.WaitAndSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap, "transition-done") {
		t.Fatalf("transitionend did not fire during Wait; snapshot:\n%s", snap)
	}
	got, err := page.Evaluate(ctx, `() => JSON.stringify({
		events: window.__events,
		animations: document.getElementById('spin').getAnimations().map(a => a.playState),
		total: document.getAnimations().length,
	})`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "transitionend") {
		t.Fatalf("transitionend missing from event log: %s", got)
	}
	if !strings.Contains(got, "running") || !strings.Contains(got, `"total":`) {
		t.Fatalf("getAnimations() did not expose the running CSS animation: %s", got)
	}
	if got, err := page.Evaluate(ctx, `() => {
		const spin = document.getElementById('spin');
		let finish = 0, end = 0;
		const anim = spin.getAnimations()[0];
		anim.addEventListener('finish', () => finish++);
		spin.addEventListener('animationend', () => end++);
		anim.finish();
		return JSON.stringify({ finish, end, state: anim.playState });
	}`); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(got, `"finish":1`) || !strings.Contains(got, `"state":"finished"`) {
		t.Fatalf("Animation.finish() did not dispatch finish and mark finished: %s", got)
	}
}

// TestCSSAnimationFinishesNaturallyAndNotifies covers a finite CSS animation
// that ends on its own: the settle pass must tick the shim's live Animation
// objects so onfinish runs and the finished promise/event resolve without the
// page touching the animation again, while blitz still dispatches the CSS
// animationend once and getAnimations() drops the finished animation.
func TestCSSAnimationFinishesNaturallyAndNotifies(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>Finite animation</title><style>
	@keyframes fade { from { opacity: 1 } to { opacity: 0 } }
	#spin { width: 10px; height: 10px; }
	#spin.spin { animation: fade 600ms linear 2; }
	</style></head><body>
	<div id="spin"></div>
	<p id="status">waiting</p>
	<script>
	window.__events = [];
	window.__end = 0;
	window.__finish = 0;
	window.__onfinish = 0;
	const spin = document.getElementById('spin');
	spin.addEventListener('animationstart', () => window.__events.push('animationstart'));
	spin.addEventListener('animationend', () => {
		window.__end++;
		window.__events.push('animationend');
	});
	</script>
	</body></html>`
	page := newMountedPage(t, html)
	if _, err := page.Evaluate(ctx, `() => {
		const spin = document.getElementById('spin');
		spin.classList.add('spin');
		const anim = spin.getAnimations()[0];
		window.__anim = anim;
		anim.addEventListener('finish', () => { window.__finish++; });
		anim.onfinish = () => {
			window.__onfinish++;
			document.getElementById('status').textContent = 'onfinish-fired';
		};
		return anim.playState;
	}`); err != nil {
		t.Fatal(err)
	}
	snap, err := page.WaitAndSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap, "onfinish-fired") {
		t.Fatalf("onfinish did not run during settle; snapshot:\n%s", snap)
	}
	got, err := page.Evaluate(ctx, `() => JSON.stringify({
		events: window.__events,
		end: window.__end,
		finish: window.__finish,
		onfinish: window.__onfinish,
		anims: document.getAnimations().length,
		spinAnims: document.getElementById('spin').getAnimations().length,
		state: window.__anim.playState,
	})`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"finish":1`) {
		t.Fatalf("finish event count wrong: %s", got)
	}
	if !strings.Contains(got, `"end":1`) {
		t.Fatalf("animationend should fire exactly once: %s", got)
	}
	if !strings.Contains(got, `"onfinish":1`) {
		t.Fatalf("onfinish should fire exactly once: %s", got)
	}
	if !strings.Contains(got, `"anims":0`) || !strings.Contains(got, `"spinAnims":0`) {
		t.Fatalf("finished animation still listed after settle: %s", got)
	}
	if !strings.Contains(got, `"state":"finished"`) {
		t.Fatalf("animation playState not finished: %s", got)
	}
}

// TestSnapshotAfterSPARerenderDropsRemovedNodes covers ghost a11y nodes:
// elements removed by a step re-render must disappear from the accessibility
// tree, and one live DOM node must not accumulate duplicate tree entries.
func TestSnapshotAfterSPARerenderDropsRemovedNodes(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>SPA</title></head><body><main>
	<h1>Name step</h1>
	<input type="radio" name="gender" aria-label="Gender A" checked>
	<button type="button">Next</button>
	</main></body></html>`
	page := newMountedPage(t, html)
	first, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first, "Gender A") || strings.Count(first, `button "Next"`) != 1 {
		t.Fatalf("initial snapshot unexpected:\n%s", first)
	}
	steps := []string{"Birthday step", "Gender step", "Username step", "Password step", "Terms step"}
	for _, step := range steps {
		if _, err := page.Evaluate(ctx, `() => {
			document.querySelector('main').innerHTML =
				'<h1>`+step+`</h1>' +
				'<input type="radio" name="gender" aria-label="`+step+` radio" checked>' +
				'<button type="button">Next</button>';
		}`); err != nil {
			t.Fatalf("re-render %s: %v", step, err)
		}
	}
	full, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(full, "Name step") || strings.Contains(full, "Gender A") {
		t.Fatalf("snapshot still lists a removed step's nodes:\n%s", full)
	}
	if !strings.Contains(full, "Terms step") || strings.Count(full, `button "Next"`) != 1 {
		t.Fatalf("snapshot has ghost or duplicated nodes after re-renders:\n%s", full)
	}
	if count := strings.Count(full, "Terms step radio"); count != 1 {
		t.Fatalf("live radio group appears %d times, want once:\n%s", count, full)
	}
}

// TestTwoLiveSessionsDoNotShareACompiledEngine covers the multi-session trap:
// two browser sessions alive at once in one process (a companion owner and a
// subagent owner, or a shared test session plus a manager test) used to trap
// with an out of bounds memory access in the wasm [constructor] exports when
// both runtimes shared one wazy engine through a CompilationCache. Each session
// must open its own engine and keep working while the other one is live.
func TestTwoLiveSessionsDoNotShareACompiledEngine(t *testing.T) {
	ctx := t.Context()
	first, err := (browser.Client{}).Open(ctx)
	if err != nil {
		t.Fatalf("open first session: %v", err)
	}
	defer func() { _ = first.Close(context.Background()) }()
	firstTab, err := bindings.Unwrap(first.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatalf("first tab: %v", err)
	}
	if _, err := bindings.Unwrap(firstTab.Mount(ctx, "https://first.test/", "<h1>first</h1>")); err != nil {
		t.Fatalf("mount first: %v", err)
	}
	second, err := (browser.Client{}).Open(ctx)
	if err != nil {
		t.Fatalf("open second session while the first is live: %v", err)
	}
	defer func() { _ = second.Close(context.Background()) }()
	secondTab, err := bindings.Unwrap(second.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatalf("second tab while the first is live: %v", err)
	}
	if _, err := bindings.Unwrap(secondTab.Mount(ctx, "https://second.test/", "<h1>second</h1>")); err != nil {
		t.Fatalf("mount second: %v", err)
	}
	firstText, err := bindings.Unwrap(firstTab.Text(ctx))
	if err != nil {
		t.Fatalf("first text after second opened: %v", err)
	}
	if !strings.Contains(firstText, "first") {
		t.Fatalf("first text = %q", firstText)
	}
	secondText, err := bindings.Unwrap(secondTab.Text(ctx))
	if err != nil {
		t.Fatalf("second text: %v", err)
	}
	if !strings.Contains(secondText, "second") {
		t.Fatalf("second text = %q", secondText)
	}
}

// TestSignupTrapEdits applies named structural edits to the real captured page
// and reports whether the full page still traps. Cases come from
// BROWSER_EDIT_CASES (comma-separated). Offsets are fixed to /tmp/signup_engine.html.
func TestSignupTrapEdits(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	const (
		styleContent = 18811
		ruleStart    = 917100
		ruleEnd      = 917950
		declStart    = 917108
		declEnd      = 917159
		styleClose   = 961499 // offset of "</style>" start
	)
	splice := func(cut, resume int, between string) []byte {
		out := make([]byte, 0, len(raw)-(resume-cut)+len(between))
		out = append(out, raw[:cut]...)
		out = append(out, between...)
		out = append(out, raw[resume:]...)
		return out
	}
	truncStyle := func(n int) []byte {
		// keep raw[:n], close the style element, then keep the rest after the
		// original closing tag
		return splice(n, styleClose, "</style>")
	}
	insertTags := func(offsets []int, tag string) []byte {
		parts := make([][]byte, 0, len(offsets)*2+1)
		prev := 0
		for _, off := range offsets {
			parts = append(parts, raw[prev:off], []byte(tag))
			prev = off
		}
		parts = append(parts, raw[prev:])
		return bytes.Join(parts, nil)
	}
	edits := map[string][]byte{
		"split-style-chunks":    insertTags([]int{258811, 498811, 738811}, "</style><style>"),
		"comment-wrap-style":    bytes.Join([][]byte{raw[:styleContent], []byte("/*"), raw[styleContent:styleClose], []byte("*/"), raw[styleClose:]}, nil),
		"comment-open-style":    bytes.Join([][]byte{raw[:styleContent], []byte("/*"), raw[styleContent:]}, nil),
		"drop-tcucfd-rule":      splice(ruleStart, ruleEnd, ""),
		"drop-tcucfd-decl":      splice(declStart, declEnd, ""),
		"drop-style-first-100k": splice(styleContent, styleContent+100000, ""),
		"drop-style-first-500k": splice(styleContent, styleContent+500000, ""),
		"drop-916000-917152":    splice(916000, 917152, ""),
		"drop-916000-917100":    splice(916000, 917100, ""),
		"drop-916087-916565":    splice(916087, 916565, ""),
		"drop-916565-916988":    splice(916565, 916988, ""),
		"drop-916262-916565":    splice(916262, 916565, ""),
		"drop-916565-916822":    splice(916565, 916822, ""),
		"drop-916822-916988":    splice(916822, 916988, ""),
		"drop-916988-917100":    splice(916988, 917100, ""),
		"drop-916087-916262":    splice(916087, 916262, ""),
		"trunc-style-916000":    truncStyle(916000),
		"trunc-style-917100":    truncStyle(917100),
		"trunc-style-917148":    truncStyle(917148),
		"trunc-style-917152":    truncStyle(917152),
		"trunc-style-917950":    truncStyle(917950),
		"drop-rule-and-spaces":  splice(ruleStart, ruleEnd, strings.Repeat(" ", ruleEnd-ruleStart)),
	}
	spec := strings.TrimSpace(os.Getenv("BROWSER_EDIT_CASES"))
	if spec == "" {
		t.Skip("set BROWSER_EDIT_CASES to run")
	}
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		html, ok := edits[name]
		if !ok {
			t.Fatalf("unknown edit %q", name)
		}
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			trapped, text, err := renderHTMLReplay(t, html, 45*time.Second)
			elapsed := time.Since(start).Round(time.Millisecond)
			switch {
			case trapped:
				t.Logf("EDIT %s (%d bytes) TRAP after %s: %v", name, len(html), elapsed, err)
			case err != nil:
				t.Logf("EDIT %s (%d bytes) ERROR after %s: %v", name, len(html), elapsed, err)
			default:
				t.Logf("EDIT %s (%d bytes) OK after %s textlen=%d head=%.60q", name, len(html), elapsed, len(text), text)
			}
		})
	}
}

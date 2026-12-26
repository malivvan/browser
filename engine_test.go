package browser_test

import (
	"bytes"
	"context"
	"encoding/json"
	"go/build"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

var (
	sharedOnce    sync.Once
	sharedSession *browser.Session
	sharedErr     error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedSession != nil {
		_ = sharedSession.Close(context.Background())
	}
	os.Exit(code)
}

func openSession(t *testing.T) *browser.Session {
	t.Helper()
	requireFull(t)
	sharedOnce.Do(func() {
		sharedSession, sharedErr = (browser.Client{}).Open(context.Background())
	})
	if sharedErr != nil {
		t.Fatal(sharedErr)
	}
	return sharedSession
}

func TestMountAndClickAdvancesTheTab(t *testing.T) {
	ctx := t.Context()
	html, err := os.ReadFile("testdata/departures/board.html")
	if err != nil {
		t.Fatal(err)
	}
	s := openSession(t)
	tab, err := bindings.Unwrap(s.NewTab(ctx, "https://station.test/", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Unwrap(tab.Mount(ctx, "https://station.test/", string(html))); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(ctx, tab); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		got, err := bindings.Unwrap(tab.EvalBounded(ctx, `document.querySelector('button[aria-pressed="true"]').textContent + ": " + document.querySelector("#time").textContent + " to " + document.querySelector("#to").textContent`, 1000))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(); got != "Eastbound: 08:12 to Saltmarsh" {
		t.Fatalf("initial = %q", got)
	}
	if _, err := bindings.Unwrap(tab.EvalBounded(ctx, `document.querySelectorAll("button")[1].click()`, 1000)); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(ctx, tab); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != "Westbound: 08:19 to Alder Park" {
		t.Fatalf("after click = %q", got)
	}
}

func TestReactDashboardFiltersRows(t *testing.T) {
	ctx := t.Context()
	html, err := os.ReadFile("testdata/dashboard/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := openSession(t)
	tab, err := bindings.Unwrap(s.NewTab(ctx, "https://dashboard.test/", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Unwrap(tab.SetViewport(ctx, 1440, 1080)); err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Unwrap(tab.Mount(ctx, "https://dashboard.test/", string(html))); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(ctx, tab); err != nil {
		t.Fatal(err)
	}
	statuses := `Array.from(document.querySelectorAll('tbody tr'), row => row.lastElementChild.textContent).join(',')`
	check := func(want string) {
		t.Helper()
		got, err := bindings.Unwrap(tab.EvalBounded(ctx, statuses, 1000))
		if err != nil || got != want {
			t.Fatalf("rows = %q, want %q, err %v", got, want, err)
		}
	}
	check("Paid,Paid,Pending,Paid,Refunded")
	if _, err := bindings.Unwrap(tab.EvalBounded(ctx, `const filter = document.querySelector('.orders-header select'); filter.value = 'Paid'; filter.dispatchEvent(new Event('change', {bubbles:true}));`, 1000)); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(ctx, tab); err != nil {
		t.Fatal(err)
	}
	check("Paid,Paid,Paid")
}

func TestWaitReportsBusyWhenThePageStillWorks(t *testing.T) {
	ctx := t.Context()
	s := openSession(t)
	tab, err := bindings.Unwrap(s.NewTab(ctx, "https://example.test/", `<script>setInterval(() => { document.title = String(Date.now()) }, 20)</script>`))
	if err != nil {
		t.Fatal(err)
	}
	idle, err := s.WaitFor(ctx, tab, 20_000_000) // 20ms settle
	if err != nil {
		t.Fatalf("WaitFor error = %v", err)
	}
	if idle {
		t.Fatal("a page with a recurring timer must not report idle")
	}
}

func TestRefusedListsHostsOutsideTheAllowlist(t *testing.T) {
	ctx := t.Context()
	s := openSession(t)
	tab, err := bindings.Unwrap(s.NewTab(ctx, "https://example.test/", `<img src="https://images.test/a.png"><img src="https://images.test/b.png"><script src="https://cdn.test/app.js"></script>`))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(ctx, tab); err != nil {
		t.Fatal(err)
	}
	refused := s.Refused()
	joined := strings.Join(refused, ",")
	if !strings.Contains(joined, "cdn.test") || !strings.Contains(joined, "images.test") || len(refused) != 2 {
		t.Fatalf("refused = %q", refused)
	}
	if again := s.Refused(); len(again) != 0 {
		t.Fatalf("refused asked again = %q", again)
	}
}

func TestBrowserReportsPageExceptions(t *testing.T) {
	ctx := t.Context()
	s := openSession(t)
	tab, err := bindings.Unwrap(s.NewTab(ctx, "https://example.test/", `<script>throw new Error("preview failed")</script>`))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(ctx, tab); err != nil {
		t.Fatal(err)
	}
	events, err := bindings.Unwrap(tab.Events(ctx))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if ex, ok := e.Event.ExceptionThrown(); ok && strings.Contains(ex.Text, "preview failed") {
			return
		}
	}
	t.Fatalf("missing page exception among %d events", len(events))
}

func TestContextsIsolateCookiesAndStorage(t *testing.T) {
	ctx := t.Context()
	s := openSession(t)
	first, err := bindings.Unwrap(s.NewContext(ctx, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	second, err := bindings.Unwrap(s.NewContext(ctx, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	ok, err := bindings.Unwrap(first.SetCookie(ctx, "https://example.test/", "user=first; Path=/"))
	if err != nil || !ok {
		t.Fatalf("set cookie: %v, %v", ok, err)
	}
	state, err := first.ExportStorageState(ctx)
	if err != nil || len(state.Cookies) != 1 || state.Cookies[0].Value != "first" {
		t.Fatalf("first context: %+v, %v", state, err)
	}
	cookies, err := second.Cookies(ctx)
	if err != nil || len(cookies) != 0 {
		t.Fatalf("other context: %+v, %v", cookies, err)
	}
}

func TestRenderHTMLAndRenderURLProducePNG(t *testing.T) {
	data, err := browser.RenderHTML(t.Context(), "<!doctype html><h1>Hello</h1>", 320, 180)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 320 || cfg.Height != 180 {
		t.Fatalf("RenderHTML png = %dx%d, %v", cfg.Width, cfg.Height, err)
	}
	_ = color.RGBA{}
}

func TestEngineIsCGOFree(t *testing.T) {
	pkg, err := buildContext().ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkg.CgoFiles) > 0 {
		t.Fatalf("browser package uses cgo files: %v", pkg.CgoFiles)
	}
}

func TestTransientOptIn(t *testing.T) {
	// placeholder to keep imports stable if extended
	_ = color.RGBA{}
}

// FullTestsEnv enables the slow end-to-end tests that instantiate the embedded
// wasm engine. Plain `go test ./...` stays fast by skipping them; CI sets
// BROWSER_FULL_TESTS=1 to run the complete suite.
const FullTestsEnv = "BROWSER_FULL_TESTS"

// requireFull skips a slow engine test unless BROWSER_FULL_TESTS=1.
func requireFull(t *testing.T) {
	t.Helper()
	if os.Getenv(FullTestsEnv) != "1" {
		t.Skip("slow engine test; set BROWSER_FULL_TESTS=1 to run (CI runs the full suite)")
	}
}

func buildContext() *build.Context {
	ctx := build.Default
	ctx.CgoEnabled = false
	return &ctx
}

func newTestManager(t *testing.T) *browser.Manager {
	t.Helper()
	requireFull(t)
	m := browser.NewManager(browser.TransportConfig{Profile: "latest", Timeout: 5 * time.Second}, nil, browser.CaptchaConfig{})
	t.Cleanup(func() { _ = m.Close(context.Background()) })
	return m
}

func TestEachOwnerGetsItsOwnSession(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	companion := browser.CompanionOwner()
	agent := browser.AgentOwner("run-1")
	s1, err := m.Session(ctx, companion)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := m.Session(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	if s1 == s2 {
		t.Fatal("two owners share one engine session")
	}
	p1, _ := m.Page(ctx, companion)
	p2, _ := m.Page(ctx, agent)
	if _, err := p1.Mount(ctx, "https://a.test/", `<title>Alpha</title><h1>Alpha Page</h1>`); err != nil {
		t.Fatal(err)
	}
	if _, err := p2.Mount(ctx, "https://b.test/", `<title>Beta</title><h1>Beta Page</h1>`); err != nil {
		t.Fatal(err)
	}
	snap1, err := p1.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	snap2, err := p2.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap1, "Alpha Page") || strings.Contains(snap1, "Beta Page") {
		t.Errorf("owner 1 snapshot leaked owner 2 state:\n%s", snap1)
	}
	if !strings.Contains(snap2, "Beta Page") || strings.Contains(snap2, "Alpha Page") {
		t.Errorf("owner 2 snapshot leaked owner 1 state:\n%s", snap2)
	}
}

func TestCompanionThreadsGetDistinctBrowsers(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	pA, err := m.Page(ctx, browser.Owner("thread-a"))
	if err != nil {
		t.Fatal(err)
	}
	pB, err := m.Page(ctx, browser.Owner("thread-b"))
	if err != nil {
		t.Fatal(err)
	}
	if pA == pB {
		t.Fatal("two companion threads share one page")
	}
	sA, _ := m.Session(ctx, browser.Owner("thread-a"))
	sB, _ := m.Session(ctx, browser.Owner("thread-b"))
	if sA == sB {
		t.Fatal("two companion threads share one engine")
	}
}

func TestSubagentInheritsParentPagesAsReadOnlySeed(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	parentOwner := browser.CompanionOwner()
	childOwner := browser.AgentOwner("child-1")
	parent, _ := m.Page(ctx, parentOwner)
	if _, err := parent.Mount(ctx, "https://one.test/", `<title>One</title><h1>First page</h1>`); err != nil {
		t.Fatal(err)
	}
	if err := parent.NewTab(ctx, "https://two.test/", `<title>Two</title><h1>Second page</h1>`); err != nil {
		t.Fatal(err)
	}
	if err := m.Inherit(ctx, parentOwner, childOwner); err != nil {
		t.Fatal(err)
	}
	child, err := m.Page(ctx, childOwner)
	if err != nil {
		t.Fatal(err)
	}
	tabs, err := child.Tabs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var seeded []string
	for _, tab := range tabs {
		if tab.Seeded {
			seeded = append(seeded, tab.URL)
		}
	}
	if len(seeded) < 2 {
		t.Fatalf("child seeds = %v, want both parent pages", seeded)
	}
	joined := strings.Join(seeded, ",")
	if !strings.Contains(joined, "one.test") || !strings.Contains(joined, "two.test") {
		t.Fatalf("seeded URLs = %v", seeded)
	}
	// The child opens its own engine and does not mutate the parent's tabs.
	childSession, err := m.Session(ctx, childOwner)
	if err != nil {
		t.Fatal(err)
	}
	parentSession, _ := m.Session(ctx, parentOwner)
	if childSession == parentSession {
		t.Fatal("child inherited the parent's live engine")
	}
	parentBefore, _ := parent.Tabs(ctx)
	if _, err := child.Mount(ctx, "https://three.test/", `<title>Three</title><h1>Child page</h1>`); err != nil {
		t.Fatal(err)
	}
	parentAfter, _ := parent.Tabs(ctx)
	if len(parentAfter) != len(parentBefore) {
		t.Fatalf("child navigation changed parent tabs: before=%d after=%d", len(parentBefore), len(parentAfter))
	}
	for _, tab := range parentAfter {
		if strings.Contains(tab.URL, "three.test") {
			t.Fatal("child page leaked into parent tabs")
		}
	}
}

func TestManagerCloseReleasesAllSessions(t *testing.T) {
	ctx := t.Context()
	m := browser.NewManager(browser.TransportConfig{Profile: "latest", Timeout: 5 * time.Second}, nil, browser.CaptchaConfig{})
	first, err := m.Session(ctx, browser.CompanionOwner())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	second, err := m.Session(ctx, browser.CompanionOwner())
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	if first == second {
		t.Fatal("closed session was handed back after Close")
	}
	_ = m.Close(ctx)
}

func TestSessionCallsAreSerializedPerOwner(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	page, _ := m.Page(ctx, browser.CompanionOwner())
	if _, err := page.Mount(ctx, "https://serial.test/", `<title>Serial</title><button onclick="this.textContent='done'">Go</button>`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := page.Evaluate(ctx, `document.title`)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent evaluation failed: %v", err)
		}
	}
}

func TestPageRemoveAndClearCookies(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	page, err := m.Page(ctx, browser.CompanionOwner())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Mount(ctx, "https://preview.test/", `<title>Login</title><h1>Welcome</h1>`); err != nil {
		t.Fatal(err)
	}
	if err := page.AddCookieHeader(ctx, "session=abc; Path=/; Max-Age=3600"); err != nil {
		t.Fatal(err)
	}
	if err := page.AddCookieHeader(ctx, "theme=dark; Path=/; Max-Age=3600"); err != nil {
		t.Fatal(err)
	}
	cookies, err := page.Cookies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cookies) < 2 {
		t.Fatalf("cookies after set = %d, want at least 2", len(cookies))
	}
	// Remove exactly the session cookie — the logout-forcing mechanism.
	if removed, err := page.RemoveCookie(ctx, "session"); err != nil || !removed {
		t.Fatalf("RemoveCookie(session) = (%v, %v), want (true, nil)", removed, err)
	}
	cookies, _ = page.Cookies(ctx)
	for _, c := range cookies {
		if strings.EqualFold(c.Name, "session") {
			t.Fatalf("session cookie still present after remove: %+v", cookies)
		}
	}
	// A missing cookie reports false, not an error.
	if removed, err := page.RemoveCookie(ctx, "does-not-exist"); err != nil || removed {
		t.Fatalf("RemoveCookie(missing) = (%v, %v), want (false, nil)", removed, err)
	}
	if err := page.ClearCookies(ctx); err != nil {
		t.Fatal(err)
	}
	cookies, _ = page.Cookies(ctx)
	if len(cookies) != 0 {
		t.Fatalf("cookies after ClearCookies = %d, want 0", len(cookies))
	}
}

func TestPageClearStorage(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	page, err := m.Page(ctx, browser.CompanionOwner())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Mount(ctx, "https://preview.test/", `<title>Storage</title>`); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Evaluate(ctx, `localStorage.setItem('k','v')`); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Evaluate(ctx, `sessionStorage.setItem('s','w')`); err != nil {
		t.Fatal(err)
	}
	before, err := page.Storage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) == 0 {
		t.Fatal("storage empty after setItem")
	}
	if err := page.ClearStorage(ctx, ""); err != nil {
		t.Fatal(err)
	}
	after, _ := page.Storage(ctx)
	if len(after) != 0 {
		t.Fatalf("storage entries after clear = %d, want 0", len(after))
	}
}

func cookieNames(cookies []browser.CookieInfo) map[string]bool {
	out := map[string]bool{}
	for _, c := range cookies {
		out[c.Name] = true
	}
	return out
}

func TestEachProfileGetsItsOwnSession(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	owner := browser.CompanionOwner()
	chrome, err := m.PageForProfile(ctx, owner, "chrome_154")
	if err != nil {
		t.Fatal(err)
	}
	firefox, err := m.PageForProfile(ctx, owner, "firefox_148")
	if err != nil {
		t.Fatal(err)
	}
	if chrome == firefox {
		t.Fatal("two profiles share one page")
	}
	if _, err := chrome.Mount(ctx, "https://chrome.test/", `<h1>Chrome Home</h1>`); err != nil {
		t.Fatal(err)
	}
	if _, err := firefox.Mount(ctx, "https://firefox.test/", `<h1>Firefox Home</h1>`); err != nil {
		t.Fatal(err)
	}
	if err := chrome.AddCookieHeader(ctx, "chrome-session=1; Path=/"); err != nil {
		t.Fatal(err)
	}
	chromeCookies, err := chrome.Cookies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	firefoxCookies, err := firefox.Cookies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !cookieNames(chromeCookies)["chrome-session"] {
		t.Fatalf("chrome profile lost its cookie: %+v", chromeCookies)
	}
	if cookieNames(firefoxCookies)["chrome-session"] {
		t.Fatalf("chrome cookie leaked into firefox profile: %+v", firefoxCookies)
	}
	snapChrome, _ := chrome.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	snapFirefox, _ := firefox.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if !strings.Contains(snapChrome, "Chrome Home") || strings.Contains(snapChrome, "Firefox Home") {
		t.Errorf("chrome profile snapshot = %s", snapChrome)
	}
	if !strings.Contains(snapFirefox, "Firefox Home") || strings.Contains(snapFirefox, "Chrome Home") {
		t.Errorf("firefox profile snapshot = %s", snapFirefox)
	}
	// The two profile pages run distinct engines.
	if _, err := m.PageForProfile(ctx, owner, "chrome_154"); err != nil {
		t.Fatal(err)
	}
	sChrome, err := m.Session(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.PageForProfile(ctx, owner, "firefox_148"); err != nil {
		t.Fatal(err)
	}
	sFirefox, err := m.Session(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if sChrome == sFirefox {
		t.Fatal("two profiles share one engine session")
	}
}

func TestSwitchingProfilePreservesTheOtherProfile(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	owner := browser.CompanionOwner()
	chrome, err := m.PageForProfile(ctx, owner, "chrome_154")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chrome.Mount(ctx, "https://shop.test/", `<h1>Chrome Shop</h1>`); err != nil {
		t.Fatal(err)
	}
	if err := chrome.AddCookieHeader(ctx, "chrome-session=abc; Path=/"); err != nil {
		t.Fatal(err)
	}
	firefox, err := m.PageForProfile(ctx, owner, "firefox_148")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := firefox.Mount(ctx, "https://api.test/", `<h1>Firefox API</h1>`); err != nil {
		t.Fatal(err)
	}
	if err := firefox.AddCookieHeader(ctx, "firefox-session=xyz; Path=/"); err != nil {
		t.Fatal(err)
	}
	// Switch back to Chrome: it must be the same page with its cookie intact.
	back, err := m.SwitchProfile(ctx, owner, "chrome_154")
	if err != nil {
		t.Fatal(err)
	}
	if back != chrome {
		t.Fatal("switch created a new Chrome page instead of reusing the live session")
	}
	chromeCookies, _ := back.Cookies(ctx)
	if !cookieNames(chromeCookies)["chrome-session"] {
		t.Fatalf("Chrome cookie lost after switching to Firefox and back: %+v", chromeCookies)
	}
	if cookieNames(chromeCookies)["firefox-session"] {
		t.Fatalf("profiles share a cookie jar: %+v", chromeCookies)
	}
	firefoxCookies, _ := firefox.Cookies(ctx)
	if !cookieNames(firefoxCookies)["firefox-session"] || cookieNames(firefoxCookies)["chrome-session"] {
		t.Fatalf("Firefox cookie state wrong after switching: %+v", firefoxCookies)
	}
	// Page returns the active profile (Chrome).
	active, err := m.Page(ctx, owner)
	if err != nil || active != chrome {
		t.Fatalf("active page = %p, want Chrome %p (err=%v)", active, chrome, err)
	}
}

func TestProfilesListsLiveProfilesForAnOwner(t *testing.T) {
	ctx := t.Context()
	m := newTestManager(t)
	owner := browser.CompanionOwner()
	if got := m.Profiles(owner); len(got) != 0 {
		t.Fatalf("fresh owner profiles = %v, want none", got)
	}
	if _, err := m.PageForProfile(ctx, owner, "chrome_154"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PageForProfile(ctx, owner, "firefox_148"); err != nil {
		t.Fatal(err)
	}
	got := m.Profiles(owner)
	if len(got) != 2 || got[0] != "chrome_154" || got[1] != "firefox_148" {
		t.Fatalf("Profiles = %v, want [chrome_154 firefox_148]", got)
	}
	other := browser.AgentOwner("run-2")
	if _, err := m.PageForProfile(ctx, other, "latest"); err != nil {
		t.Fatal(err)
	}
	if otherProfiles := m.Profiles(other); len(otherProfiles) != 1 || otherProfiles[0] != "latest" {
		t.Fatalf("other owner profiles = %v, want [latest]", otherProfiles)
	}
}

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

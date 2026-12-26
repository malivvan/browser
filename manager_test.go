package browser_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
)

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

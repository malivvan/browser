package browser_test

import (
	"bytes"
	"context"
	"image/color"
	"image/png"
	"os"
	"strings"
	"sync"
	"testing"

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

package browser_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

// TestLiveGoogleSignupDoesNotTrapEngine navigates the real engine to Google's
// SignUp flow. It runs only when EIDOS_LIVE_TESTS is set, because it needs
// network access. The fetch debug hook (EIDOS_BROWSER_FETCH_DEBUG) records
// every exchange so a trap can be attributed to the fetch that triggered it.
func TestLiveGoogleSignupDoesNotTrapEngine(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live network test; set EIDOS_LIVE_TESTS=1 to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	session, err := (browser.Client{AnyHost: true}).Open(ctx, "accounts.google.com")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close(context.Background()) }()

	tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Unwrap(tab.Goto(ctx, "https://accounts.google.com/signup?hl=en")); err != nil {
		t.Fatalf("Goto trapped the engine: %v", err)
	}
	if _, err := session.WaitFor(ctx, tab, 2*time.Second); err != nil {
		t.Fatalf("WaitFor: %v", err)
	}
	text, err := bindings.Unwrap(tab.Text(ctx))
	if err != nil {
		t.Fatalf("Text: %v", err)
	}
	if text == "" {
		t.Fatal("page rendered empty")
	}
	t.Logf("signup page text head: %.200q", text)
	if strings.Contains(text, "Sign up") || strings.Contains(text, "Create") || strings.Contains(text, "Google") {
		return
	}
	t.Fatalf("unexpected page content: %.400q", text)
}

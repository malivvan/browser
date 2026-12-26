package browser

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser/bindings"
)

func TestRecoverRecreatesTheEngineAfterACrash(t *testing.T) {
	requireFull(t)
	ctx := t.Context()
	m := NewManager(TransportConfig{Profile: "latest", Timeout: 5 * time.Second}, nil, CaptchaConfig{})
	defer m.Close(context.Background())
	page, err := m.Page(ctx, CompanionOwner())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Mount(ctx, "https://crash.test/", `<title>Before</title><h1>Before Crash</h1>`); err != nil {
		t.Fatal(err)
	}
	// Simulate the engine dying mid-session: the crash probe reports a dead
	// engine, so failed() resets the page instead of returning a bare error.
	page.engineClosed = func(context.Context, browser.Tab) (bool, error) {
		return false, errors.New("engine trapped")
	}
	page.mu.Lock()
	err = page.failed(ctx, errors.New("evaluation failed"))
	page.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "crashed the browser") {
		t.Fatalf("failed() err = %v, want crashed browser error", err)
	}
	// The next navigation opens a fresh engine.
	page.engineClosed = nil
	snap, err := page.Mount(ctx, "https://crash.test/", `<title>After</title><h1>After Crash</h1>`)
	if err != nil {
		t.Fatalf("mount after crash: %v", err)
	}
	if !strings.Contains(snap, "After Crash") {
		t.Fatalf("recreated engine snapshot:\n%s", snap)
	}
}

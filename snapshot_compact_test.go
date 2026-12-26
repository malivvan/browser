package browser_test

import (
	"fmt"
	"strings"
	"testing"

	browser "github.com/malivvan/browser"
)

func TestCompactSnapshotIsDefaultAndCapsText(t *testing.T) {
	ctx := t.Context()
	long := strings.Repeat("word ", 120)
	html := `<!doctype html><html><body><p id="long">` + long + `</p><button>Go</button></body></html>`
	page := newMountedPage(t, html)

	compact, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(compact, "…") {
		t.Fatalf("compact snapshot did not clip long text:\n%s", compact)
	}
	if strings.Contains(compact, strings.Repeat("word ", 60)) {
		t.Fatalf("compact snapshot kept an unbounded text node:\n%s", compact)
	}
	if !strings.Contains(compact, `button "Go"`) || !strings.Contains(compact, "[ref=e") {
		t.Fatalf("compact snapshot dropped an actionable ref/label:\n%s", compact)
	}

	verbose, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true, Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(verbose, strings.TrimSpace(long)) {
		t.Fatalf("verbose snapshot did not keep the full text:\n%s", verbose)
	}
}

func TestCompactCollapsesLongStaticLists(t *testing.T) {
	ctx := t.Context()
	var items strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&items, "<p>List item %d</p>", i)
	}
	html := `<!doctype html><html><body><div id="list">` + items.String() + `</div></body></html>`
	page := newMountedPage(t, html)

	compact, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(compact, "... (+12 items)") {
		t.Fatalf("compact snapshot did not collapse the 20-item list:\n%s", compact)
	}
	if strings.Contains(compact, "List item 19") {
		t.Fatalf("compact snapshot kept items past the collapse point:\n%s", compact)
	}
	verbose, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true, Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(verbose, "List item 19") || strings.Contains(verbose, "... (+12 items)") {
		t.Fatalf("verbose snapshot did not restore the full list:\n%s", verbose)
	}
}

func TestCompactDropsDuplicateLiveRegionEcho(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><body>
<p id="value">alpha-value</p>
<div role="status" aria-live="polite">alpha-value</div>
</body></html>`
	page := newMountedPage(t, html)

	compact, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(compact, "- status") {
		t.Fatalf("compact snapshot kept the duplicated live-region echo:\n%s", compact)
	}
	if count := strings.Count(compact, "alpha-value"); count != 1 {
		t.Fatalf("compact snapshot has %d copies of alpha-value, want 1:\n%s", count, compact)
	}
	verbose, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true, Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(verbose, "- status") {
		t.Fatalf("verbose snapshot dropped the live region:\n%s", verbose)
	}
}

func TestCompactDedupesRepeatedNonInteractiveSiblingsOnly(t *testing.T) {
	ctx := t.Context()
	var cards strings.Builder
	for i := 0; i < 5; i++ {
		cards.WriteString(`<p>Same card</p>`)
	}
	var buttons strings.Builder
	for i := 0; i < 5; i++ {
		buttons.WriteString(`<button>Buy</button>`)
	}
	html := `<!doctype html><html><body><div id="cards">` + cards.String() + `</div><div id="buttons">` + buttons.String() + `</div></body></html>`
	page := newMountedPage(t, html)

	compact, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(compact, "×5") {
		t.Fatalf("compact snapshot did not dedupe identical sibling structures:\n%s", compact)
	}
	if count := strings.Count(compact, "Same card"); count != 1 {
		t.Fatalf("compact snapshot has %d copies of repeated card, want 1:\n%s", count, compact)
	}
	if count := strings.Count(compact, `button "Buy"`); count != 5 {
		t.Fatalf("compact snapshot dropped actionable siblings: %d Buy buttons, want 5:\n%s", count, compact)
	}
	verbose, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true, Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(verbose, "Same card"); count != 5 {
		t.Fatalf("verbose snapshot has %d copies of repeated card, want 5:\n%s", count, verbose)
	}
}

func TestCompactSnapshotKeepsActionableRefsUnderTokenBudget(t *testing.T) {
	ctx := t.Context()
	var body strings.Builder
	body.WriteString(`<nav aria-label="Main">`)
	for i := 0; i < 5; i++ {
		fmt.Fprintf(&body, `<a href="/l%d">Nav %d</a>`, i, i)
	}
	body.WriteString(`</nav><main>`)
	body.WriteString(`<h1>Create your account</h1>`)
	body.WriteString(`<p>` + strings.Repeat("Long explanatory sentence. ", 30) + `</p>`)
	body.WriteString(`<div role="status" aria-live="polite">Create your account</div>`)
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&body, `<p>Repeated help paragraph %d with enough words to matter</p>`, i)
	}
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&body, `<input aria-label="Field %d" name="f%d" type="text">`, i, i)
	}
	body.WriteString(`<button>Back</button><button>Next</button><button>More options</button>`)
	body.WriteString(`</main><footer><a href="/privacy">Privacy</a></footer>`)
	html := `<!doctype html><html><head><title>Sign up</title></head><body>` + body.String() + `</body></html>`
	page := newMountedPage(t, html)

	compact, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	// Rough token estimate (~4 chars per token): a signup-sized page must stay
	// under ~2k tokens.
	if estimate := len(compact) / 4; estimate > 2000 {
		t.Fatalf("compact snapshot is ~%d tokens (%d bytes), want under 2000:\n%s", estimate, len(compact), compact)
	}
	for i := 0; i < 12; i++ {
		label := fmt.Sprintf("Field %d", i)
		if !strings.Contains(compact, label) {
			t.Fatalf("compact snapshot missing actionable field %q:\n%s", label, compact)
		}
	}
	for _, label := range []string{"Back", "Next", "More options", "Privacy"} {
		if !strings.Contains(compact, label) {
			t.Fatalf("compact snapshot missing actionable label %q:\n%s", label, compact)
		}
	}
	if !strings.Contains(compact, "... (+") {
		t.Fatalf("compact snapshot did not collapse repeated help paragraphs:\n%s", compact)
	}
	if strings.Contains(compact, `- status`) {
		t.Fatalf("compact snapshot kept duplicate live-region echo:\n%s", compact)
	}
	if strings.Contains(compact, strings.Repeat("Long explanatory sentence. ", 10)) {
		t.Fatalf("compact snapshot did not clip the long paragraph:\n%s", compact)
	}
}

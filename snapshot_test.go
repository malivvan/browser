package browser_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	browser "github.com/malivvan/browser"
)

const snapshotFixture = `<!doctype html><html lang="en"><head><title>Snap Test</title></head><body>
<nav aria-label="Main"><a href="/a">Home</a><a href="/b">About</a><a href="/c">Contact</a></nav>
<main>
<h1>Snap Test</h1>
<p id="status">alpha</p>
<p id="static">static-label</p>
<form><input name="email" type="email"><button type="submit">Send</button></form>
<table><caption>Rows</caption><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table>
<div><button id="act" type="button" onclick="document.querySelector('#status').textContent='clicked'">Do</button></div>
<div><button id="del1">Delete</button><button name="confirm">Delete</button></div>
</main>
<footer><a href="/x">Footer link</a></footer>
</body></html>`

func newMountedPage(t *testing.T, html string) *browser.Page {
	t.Helper()
	requireFull(t)
	ctx := t.Context()
	m := newTestManager(t)
	page, err := m.Page(ctx, browser.CompanionOwner())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Mount(ctx, "https://snap.test/page", html); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestDeltaSnapshotReturnsOnlyChangedBranches(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	full, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"alpha", "static-label"} {
		if !strings.Contains(full, want) {
			t.Fatalf("full snapshot missing %q:\n%s", want, full)
		}
	}
	if _, err := page.Evaluate(ctx, `() => { document.querySelector('#status').textContent = 'beta' }`); err != nil {
		t.Fatal(err)
	}
	delta, err := page.WaitAndSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(delta, "beta") {
		t.Errorf("delta missing changed branch:\n%s", delta)
	}
	if strings.Contains(delta, "static-label") {
		t.Errorf("delta returned an unchanged branch:\n%s", delta)
	}
	if strings.Contains(delta, "alpha") {
		t.Errorf("delta returned the old value:\n%s", delta)
	}
	if !strings.Contains(delta, "unchanged elements") {
		t.Errorf("delta missing elision marker:\n%s", delta)
	}
}

func TestDeltaSnapshotKeepsRefsStable(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	full, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	ref := refForLine(t, full, `button "Do"`)
	if _, err := page.Evaluate(ctx, `() => { document.querySelector('#status').textContent = 'beta' }`); err != nil {
		t.Fatal(err)
	}
	if _, err := page.WaitAndSnapshot(ctx); err != nil {
		t.Fatal(err)
	}
	delta, err := page.Click(ctx, ref, 0, 0)
	if err != nil {
		t.Fatalf("click by old ref %s: %v", ref, err)
	}
	if !strings.Contains(delta, "clicked") {
		t.Errorf("click did not advance the page:\n%s", delta)
	}
}

func TestFullSnapshotFlagRestoresTheWholeTree(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	if _, err := page.Evaluate(ctx, `() => { document.querySelector('#status').textContent = 'beta' }`); err != nil {
		t.Fatal(err)
	}
	if _, err := page.WaitAndSnapshot(ctx); err != nil {
		t.Fatal(err)
	}
	full, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(full, "static-label") || !strings.Contains(full, "beta") {
		t.Errorf("full snapshot missing restored content:\n%s", full)
	}
}

func TestOutlineCollapsesNavFooterAndAddsExcerpt(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	outline, err := page.Snapshot(ctx, browser.SnapshotOptions{Outline: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outline, "[navigation: 3 links]") {
		t.Errorf("outline did not collapse navigation:\n%s", outline)
	}
	if strings.Contains(outline, "Contact") {
		t.Errorf("outline leaked collapsed nav links:\n%s", outline)
	}
	if !strings.Contains(outline, "Excerpt:") || !strings.Contains(outline, "static-label") {
		t.Errorf("outline missing page excerpt:\n%s", outline)
	}
}

func TestSnapshotCarriesAnExtractBlock(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap, "Extract:") || !strings.Contains(snap, "title=") {
		t.Errorf("snapshot missing extract block:\n%s", snap)
	}
	if !strings.Contains(snap, "headings(") || !strings.Contains(snap, "forms=1") || !strings.Contains(snap, "tables=2x2") {
		t.Errorf("extract block missing structured facts:\n%s", snap)
	}
}

func TestSelectorProjectionReturnsMatchedElementsWithRefs(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Selector: "#status"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap, "alpha") {
		t.Errorf("projection missing matched text:\n%s", snap)
	}
	if strings.Contains(snap, "static-label") {
		t.Errorf("projection leaked unmatched elements:\n%s", snap)
	}
	if !strings.Contains(snap, "[ref=e") {
		t.Errorf("projection missing refs:\n%s", snap)
	}
}

func TestSelectorProjectionIsStillDeltaAware(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	if _, err := page.Snapshot(ctx, browser.SnapshotOptions{Selector: "#status", Full: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Evaluate(ctx, `new Promise(resolve => setTimeout(() => { document.querySelector('#status').textContent = 'gamma'; requestAnimationFrame(() => resolve('ok')) }, 20))`); err != nil {
		t.Fatal(err)
	}
	delta, err := page.Snapshot(ctx, browser.SnapshotOptions{Selector: "#status"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(delta, "gamma") {
		t.Errorf("selector delta missing change:\n%s", delta)
	}
}

func TestSelectorNoMatchIsClear(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	_, err := page.Snapshot(ctx, browser.SnapshotOptions{Selector: "#does-not-exist"})
	if err == nil || !strings.Contains(err.Error(), "no elements match") {
		t.Fatalf("err = %v, want no elements match", err)
	}
}

func TestAmbiguityHintDisambiguatesSameNamedControls(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap, `[path=#del1]`) {
		t.Errorf("missing id ambiguity hint:\n%s", snap)
	}
	if !strings.Contains(snap, `[path=button[name="confirm"]]`) {
		t.Errorf("missing attribute ambiguity hint:\n%s", snap)
	}
}

func TestFindReturnsRefsAndHintsNotRawNodes(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, snapshotFixture)
	matches, err := page.Find(ctx, "button")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) < 3 {
		t.Fatalf("matches = %+v", matches)
	}
	seenHint := false
	for _, m := range matches {
		if !strings.HasPrefix(m.Ref, "e") {
			t.Errorf("match ref = %q", m.Ref)
		}
		if m.Role != "button" {
			t.Errorf("match role = %q", m.Role)
		}
		if strings.Contains(m.Name, "Delete") && m.Hint != "" {
			seenHint = true
		}
	}
	if !seenHint {
		t.Errorf("duplicate Delete buttons had no distinguishing hint: %+v", matches)
	}
	none, err := page.Find(ctx, ".nothing-here")
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("expected no matches, got %+v", none)
	}
}

func refForLine(t *testing.T, snap, contains string) string {
	t.Helper()
	for _, line := range strings.Split(snap, "\n") {
		if strings.Contains(line, contains) {
			start := strings.Index(line, "[ref=")
			if start < 0 {
				continue
			}
			rest := line[start+len("[ref="):]
			end := strings.Index(rest, "]")
			if end < 0 {
				continue
			}
			return rest[:end]
		}
	}
	t.Fatalf("no snapshot line with %q in:\n%s", contains, snap)
	return ""
}

func TestSecretFieldIsRedactedInSnapshot(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><input id="token" type="text" value="hunter2"></body></html>`)
	if _, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true}); err != nil {
		t.Fatal(err)
	}
	page.MarkSecretNode("#token")
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snap, "hunter2") {
		t.Errorf("secret value leaked into snapshot:\n%s", snap)
	}
	if !strings.Contains(snap, "••••") {
		t.Errorf("redacted placeholder missing:\n%s", snap)
	}
}

var _ = context.Background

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

const spaLandingFixture = `<!doctype html><html><head><title>Step 1</title></head><body>
<main>
<h1>Name step</h1>
<input name="first" aria-label="First name" style="display:block;width:200px;height:30px">
<button type="button" onclick="document.querySelector('#status').textContent='step1-clicked'">Next</button>
<p id="status">idle-one</p>
</main>
</body></html>`

func TestSoftStepTransitionRebuildsFullSnapshot(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, spaLandingFixture)
	if _, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Evaluate(ctx, `() => {
		history.pushState({}, '', '/step2');
		document.title = 'Step 2';
		document.querySelector('main').innerHTML = '<h1>Birthday step</h1><input name="phone" aria-label="Phone number" style="display:block;width:200px;height:30px"><button type="button">Next</button><p id="status">step-two</p>';
	}`); err != nil {
		t.Fatal(err)
	}
	delta, err := page.WaitAndSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(delta, "Birthday step") || !strings.Contains(delta, "Phone number") {
		t.Fatalf("soft step transition did not return the new step's full tree:\n%s", delta)
	}
	if strings.Contains(delta, "(no changes since the last snapshot)") {
		t.Fatalf("soft step transition returned a stale no-changes delta:\n%s", delta)
	}
	if strings.Contains(delta, "Name step") || strings.Contains(delta, "First name") {
		t.Fatalf("soft step snapshot still shows the previous step:\n%s", delta)
	}
}

func TestTitleChangeAloneForcesFullSnapshot(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, spaLandingFixture)
	if _, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Evaluate(ctx, `() => {
		document.title = 'Step 1 (updated)';
		document.querySelector('#status').textContent = 'idle-two';
	}`); err != nil {
		t.Fatal(err)
	}
	out, err := page.WaitAndSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "idle-two") {
		t.Fatalf("delta missing changed status:\n%s", out)
	}
	// A title change is a soft step transition: the whole tree is rebuilt, so
	// unchanged branches such as the h1 are present instead of elided.
	if !strings.Contains(out, "Name step") || !strings.Contains(out, "First name") {
		t.Fatalf("title change did not rebuild the full tree:\n%s", out)
	}
}

func TestSettlePassPumpsQueuedFrameContent(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><body>
<div id="root"></div>
<p id="status">idle</p>
<script>
requestAnimationFrame(() => {
  document.querySelector('#root').innerHTML = '<button>Queued Frame Button</button>';
});
</script>
</body></html>`
	page := newMountedPage(t, html)
	// Force a second frame's worth of work right before snapshotting.
	if _, err := page.Evaluate(ctx, `() => { requestAnimationFrame(() => { document.querySelector('#status').textContent = 'frame-ran'; }); return true }`); err != nil {
		t.Fatal(err)
	}
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap, "Queued Frame Button") || !strings.Contains(snap, "frame-ran") {
		t.Fatalf("settle pass did not run queued requestAnimationFrame callbacks:\n%s", snap)
	}
}

func TestDeltaContentHashDoesNotReEmitUnchangedFooter(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><head><title>Hash Delta</title></head><body>
<nav aria-label="Main"><a href="/a">Home</a><a href="/b">About</a><a href="/c">Contact</a></nav>
<main><p id="status">one</p><p id="fixed">never-changes</p></main>
<footer aria-label="Footer"><a href="/x">Footer Link</a><a href="/y">Privacy</a></footer>
</body></html>`
	page := newMountedPage(t, html)
	if _, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"two", "three"} {
		if _, err := page.Evaluate(ctx, `() => { document.querySelector('#status').textContent = '`+want+`' }`); err != nil {
			t.Fatal(err)
		}
		delta, err := page.WaitAndSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(delta, want) {
			t.Fatalf("delta %d missing changed value %q:\n%s", i+1, want, delta)
		}
		for _, stale := range []string{"Footer Link", "Privacy", "never-changes"} {
			if strings.Contains(delta, stale) {
				t.Fatalf("delta %d re-emitted unchanged subtree %q:\n%s", i+1, stale, delta)
			}
		}
		if !strings.Contains(delta, "unchanged elements") {
			t.Fatalf("delta %d missing elision marker:\n%s", i+1, delta)
		}
	}
}

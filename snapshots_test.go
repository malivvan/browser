package browser_test

import (
	"context"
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

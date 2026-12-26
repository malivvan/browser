package browser_test

import (
	"strings"
	"testing"

	browser "github.com/malivvan/browser"
)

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

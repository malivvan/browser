package browser_test

import (
	"strings"
	"testing"

	browser "github.com/malivvan/browser"
)

func TestClickInsideTargetDescendantIsNotAnOverlay(t *testing.T) {
	ctx := t.Context()
	inner := strings.Repeat(`<div style="width:100%;height:100%;display:block">`, 20) +
		`<span style="display:block;width:100%;height:100%">Next</span>` +
		strings.Repeat(`</div>`, 20)
	html := `<!doctype html><html><body>` +
		`<button id="next" style="position:relative;display:block;width:200px;height:60px" ` +
		`onclick="document.querySelector('#out').textContent='clicked-through-descendant'">` + inner + `</button>` +
		`<p id="out">idle</p></body></html>`
	page := newMountedPage(t, html)
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	ref := refForLine(t, snap, `button "Next"`)
	out, err := page.Click(ctx, ref, 0, 0)
	if err != nil {
		t.Fatalf("click on a button covered by its own descendant failed: %v\nsnapshot:\n%s", err, snap)
	}
	if !strings.Contains(out, "clicked-through-descendant") {
		t.Fatalf("click did not reach the button:\n%s", out)
	}
}

func TestClickSelectorPrefersVisibleDuplicate(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><body>
<div style="display:none">
  <button class="next" onclick="document.querySelector('#out').textContent='wrong-hidden-one'">Next</button>
  <button class="next" onclick="document.querySelector('#out').textContent='wrong-hidden-two'">Next</button>
</div>
<button class="next" style="display:block;width:0;height:0;padding:0;border:0;overflow:hidden" onclick="document.querySelector('#out').textContent='wrong-zero-size'">Next</button>
<button class="next" style="display:block;width:160px;height:40px" onclick="document.querySelector('#out').textContent='visible-clicked'">Next</button>
<p id="out">idle</p>
</body></html>`
	page := newMountedPage(t, html)
	out, err := page.Click(ctx, ".next", 0, 0)
	if err != nil {
		t.Fatalf("click by selector with hidden duplicate matches failed: %v", err)
	}
	if !strings.Contains(out, "visible-clicked") {
		t.Fatalf("click hit a hidden duplicate instead of the visible button:\n%s", out)
	}
}

func TestSeveralVisibleCandidatesStillError(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><body>
<button class="dup" style="display:block;width:80px;height:30px">One</button>
<button class="dup" style="display:block;width:80px;height:30px">Two</button>
</body></html>`
	page := newMountedPage(t, html)
	_, err := page.Click(ctx, ".dup", 0, 0)
	if err == nil || !strings.Contains(err.Error(), "visible elements match") {
		t.Fatalf("err = %v, want several visible elements error", err)
	}
}

func TestTypeAndFillSelectorPreferVisibleDuplicate(t *testing.T) {
	ctx := t.Context()
	html := `<!doctype html><html><body>
<input name="email" type="email" style="display:none" value="hidden-copy">
<input name="email" type="email" style="display:block;width:220px;height:30px">
<input id="other" name="other" style="display:block;width:220px;height:30px">
<input name="other" style="display:none" value="hidden-other">
<p id="out">idle</p></body></html>`
	page := newMountedPage(t, html)
	if _, err := page.Type(ctx, `input[name="email"]`, "me@example.test", false); err != nil {
		t.Fatalf("type selector matching hidden+visible failed: %v", err)
	}
	value, err := page.Evaluate(ctx, `document.querySelector('input[name="email"]:not([style*="display:none"])').value`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(value, "me@example.test") {
		t.Fatalf("visible email input value = %q", value)
	}
	if err := page.FillField(ctx, `input[name="other"]`, "filled"); err != nil {
		t.Fatalf("fill selector matching visible+hidden failed: %v", err)
	}
	other, err := page.Evaluate(ctx, `document.querySelector('#other').value`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(other, "filled") {
		t.Fatalf("visible other input value = %q", other)
	}
}

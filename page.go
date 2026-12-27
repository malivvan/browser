package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	browser "github.com/malivvan/browser/bindings"
	"github.com/malivvan/browser/extract"
	"github.com/malivvan/browser/internal/retry"
)

var snapshotRef = regexp.MustCompile(`^e[0-9]+$`)

// Navigate opens rawURL in the owner's page and returns the full snapshot. The
// URL is checked against the network policy before any connection is opened.
// profile optionally overrides the configured browser fingerprint (empty keeps
// the configured default). wait controls whether the page settles first.
func (p *Page) Navigate(ctx context.Context, rawURL, profile string, wait bool) (string, error) {
	target := p
	if strings.TrimSpace(profile) != "" {
		// Switching profile selects that profile's page; the previous profile's
		// engine, cookies and tabs stay alive.
		switched, err := p.m.SwitchProfile(ctx, p.owner, profile)
		if err != nil {
			return "", err
		}
		target = switched
	}
	target.mu.Lock()
	defer target.mu.Unlock()
	// Navigation is a fresh context: render a full snapshot, not a delta.
	text, err := target.navigateLocked(ctx, rawURL, wait)
	if err != nil {
		return "", target.failed(ctx, err)
	}
	return text, nil
}

func (p *Page) navigateLocked(ctx context.Context, rawURL string, wait bool) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("browser_navigate: url is required")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if err := CheckURLPolicy(u, p.m.hosts); err != nil {
		return "", err
	}
	// A navigation replaces the document: release last document's Go-side
	// per-document tables, and after enough navigations recycle the tab so the
	// engine can release the previous DOM/CSSOM heaps and resource cache.
	p.resetDocumentCachesLocked()
	if p.navCount >= maxNavigationsPerTab {
		p.navCount = 0
		if err := p.recycleTabLocked(ctx); err != nil {
			return "", err
		}
	} else if err := p.ensureTabLocked(ctx); err != nil {
		return "", err
	}
	p.navCount++
	tab, err := p.tabLocked()
	if err != nil {
		return "", err
	}
	// The events before this navigation are not its own.
	_ = p.drainLocked(ctx, tab)
	if _, err := browser.Unwrap(tab.Goto(ctx, rawURL)); err != nil {
		return "", err
	}
	// wait selects whether future timers get a short settling period before the
	// snapshot is taken; without it, the wait stops as soon as only future
	// timers remain.
	settle := time.Duration(0)
	if wait {
		settle = 2 * time.Second
	}
	if _, err := p.engine.WaitFor(ctx, tab, settle); err != nil && !errors.Is(err, ErrBusy) {
		return "", err
	}
	if p.drainLocked(ctx, tab) {
		return "", fmt.Errorf("%s did not load", rawURL)
	}
	res, err := tab.LastResponse(ctx)
	if err != nil {
		return "", err
	}
	if res == nil || res.URL == "about:blank" {
		return "", fmt.Errorf("%s did not load: its host may not be one this browser reaches", rawURL)
	}
	p.discoverWebMCPLocked(ctx, tab)
	return p.snapshotLocked(ctx, SnapshotOptions{Full: true})
}

// Mount loads an offline HTML document into the active tab (creating one if
// needed). It is the test and fixture seam.
func (p *Page) Mount(ctx context.Context, rawURL, html string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureTabLocked(ctx); err != nil {
		return "", p.failed(ctx, err)
	}
	tab, err := p.tabLocked()
	if err != nil {
		return "", err
	}
	if rawURL == "" {
		rawURL = "about:blank"
	}
	p.resetDocumentCachesLocked()
	if _, err := browser.Unwrap(tab.Mount(ctx, rawURL, html)); err != nil {
		return "", p.failed(ctx, err)
	}
	if _, err := p.engine.WaitFor(ctx, tab, 0); err != nil && !errors.Is(err, ErrBusy) {
		return "", p.failed(ctx, err)
	}
	_ = p.drainLocked(ctx, tab)
	p.discoverWebMCPLocked(ctx, tab)
	return p.snapshotLocked(ctx, SnapshotOptions{Full: true})
}

// OpenURLInTab navigates the active tab without validating policy again (used
// for seeded pages the child explicitly re-opens through Navigate).
func (p *Page) WaitAndSnapshot(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return "", err
	}
	if err := p.engine.Wait(ctx, tab); err != nil && !errors.Is(err, ErrBusy) {
		return "", p.failed(ctx, err)
	}
	return p.snapshotLocked(ctx, SnapshotOptions{})
}

func (p *Page) drainLocked(ctx context.Context, tab browser.Tab) (failed bool) {
	events, err := browser.Unwrap(tab.Events(ctx))
	if err != nil {
		return false
	}
	for _, e := range events {
		if _, ok := e.Event.NavigationFailed(); ok {
			failed = true
		}
		if thrown, ok := e.Event.ExceptionThrown(); ok {
			p.logLocked(fmt.Sprintf("Page error: %s (%s:%d)", thrown.Text, thrown.Filename, thrown.Line))
		}
		if logged, ok := e.Event.Console(); ok && logged.F0 == browser.ConsoleLevelError {
			p.logLocked("Console error: " + consoleText(logged.F1))
		}
	}
	return failed
}

// logLocked appends one page error while keeping the list bounded.
func (p *Page) logLocked(line string) {
	p.logged = append(p.logged, line)
	if len(p.logged) > maxLoggedErrors {
		p.logged = append([]string(nil), p.logged[len(p.logged)-maxLoggedErrors:]...)
	}
}

func consoleText(arguments string) string {
	var args []struct {
		Type, ClassName string
		Value           json.RawMessage
	}
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return arguments
	}
	parts := make([]string, len(args))
	for i, a := range args {
		var text string
		switch {
		case len(a.Value) > 0 && a.Value[0] == '"' && json.Unmarshal(a.Value, &text) == nil:
			parts[i] = text
		case len(a.Value) > 0:
			parts[i] = string(a.Value)
		case a.ClassName != "":
			parts[i] = a.ClassName
		default:
			parts[i] = a.Type
		}
	}
	return strings.Join(parts, " ")
}

// Evaluate runs source in the main frame and returns its value as text. It is
// wrapped in panic recovery; an engine crash resets the page.
func (p *Page) Evaluate(ctx context.Context, source string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		trimmed := strings.TrimRight(strings.TrimSpace(source), ";")
		if trimmed == "" {
			return "", errors.New("browser_evaluate: function or expression is required")
		}
		value, err := p.engine.Evaluate(ctx, tab, boundedEvaluateScript(trimmed, false))
		if err != nil {
			return "", p.failed(ctx, err)
		}
		return truncateEvaluateText(value, maxEvaluateResultBytes), nil
	})
}

// EvaluateJSON evaluates a function or expression and returns its JSON value.
func (p *Page) EvaluateJSON(ctx context.Context, function string) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (json.RawMessage, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return nil, err
		}
		source := strings.TrimRight(strings.TrimSpace(function), ";")
		value, err := p.engine.Evaluate(ctx, tab, boundedEvaluateScript(source, true))
		if err != nil {
			return nil, p.failed(ctx, err)
		}
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return json.RawMessage("null"), nil
		}
		if json.Valid([]byte(trimmed)) {
			return json.RawMessage(trimmed), nil
		}
		encoded, _ := json.Marshal(truncateEvaluateText(trimmed, maxEvaluateResultBytes))
		return encoded, nil
	})
}

// nodeLocked resolves a target: a snapshot ref ("e123") or a CSS selector. A
// selector matching several elements prefers the one visible candidate: signup
// and SPA pages keep hidden duplicate copies of forms and buttons, and the
// first DOM match is not the actionable one. An error remains when several
// VISIBLE elements match.
func (p *Page) nodeLocked(ctx context.Context, tab browser.Tab, target string) (browser.NodeHandle, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return browser.NodeHandle{}, errors.New("target is required: a ref from the snapshot or a CSS selector")
	}
	if handle, ok := p.refs[target]; ok {
		// A ref outlives the DOM node it names: an SPA re-render can replace or
		// remove the element between the snapshot and the action. Check the
		// handle before any geometry/input call so a stale ref becomes a clean
		// error instead of reaching node-box with a missing node, and drop the
		// dead ref so later snapshots stop advertising it.
		state, err := browser.Unwrap(tab.NodeState(ctx, handle))
		if err == nil && !state.Connected {
			err = browser.DomErrorMissing()
		}
		if err != nil {
			var domErr browser.DomError
			if errors.As(err, &domErr) && domErr.Case != browser.DomErrorCaseFailed {
				delete(p.refs, target)
				return browser.NodeHandle{}, fmt.Errorf("element ref %q is stale: the element is no longer in the page: take a new browser_snapshot", target)
			}
			return browser.NodeHandle{}, freshError(err)
		}
		return handle, nil
	}
	if snapshotRef.MatchString(target) {
		return browser.NodeHandle{}, fmt.Errorf("no element %q in the page's snapshots: take a new browser_snapshot", target)
	}
	found, err := browser.Unwrap(tab.QuerySelectorAll(ctx, nil, target))
	if err != nil {
		return browser.NodeHandle{}, fmt.Errorf("%q is no ref of the page's snapshots and no selector: take a new browser_snapshot (%w)", target, err)
	}
	switch len(found) {
	case 0:
		return browser.NodeHandle{}, fmt.Errorf("no element is %q: take a new browser_snapshot", target)
	case 1:
		return found[0], nil
	default:
		visible := make([]browser.NodeHandle, 0, len(found))
		for _, handle := range found {
			if nodeIsVisible(ctx, tab, handle) {
				visible = append(visible, handle)
			}
		}
		switch len(visible) {
		case 1:
			return visible[0], nil
		case 0:
			return browser.NodeHandle{}, fmt.Errorf("%d elements match %q but none is visible: take a new browser_snapshot or use a ref", len(found), target)
		default:
			return browser.NodeHandle{}, fmt.Errorf("%d visible elements match %q (%d total): name one by its ref or a selector that matches it alone", len(visible), target, len(found))
		}
	}
}

// nodeIsVisible reports whether the node is rendered with a non-empty layout
// box. The engine's NodeState.Visible already folds display:none, visibility
// and zero-size rects; NodeBox is a second opinion for engines that answer one
// without the other.
func nodeIsVisible(ctx context.Context, tab browser.Tab, handle browser.NodeHandle) bool {
	if state, err := browser.Unwrap(tab.NodeState(ctx, handle)); err == nil && state.Visible {
		return true
	}
	if box, err := browser.Unwrap(tab.NodeBox(ctx, handle)); err == nil && box != nil && box.Width > 0 && box.Height > 0 {
		return true
	}
	return false
}

func isDescendantOfHandle(ctx context.Context, tab browser.Tab, candidate browser.NodeHandle, ancestorID uint64) bool {
	for depth := 0; depth < 64; depth++ {
		if candidate.Node == ancestorID {
			return true
		}
		node, err := browser.Unwrap(tab.AxNode(ctx, candidate))
		if err != nil || node.Parent == nil {
			return false
		}
		if node.Parent.Node == ancestorID {
			return true
		}
		candidate = *node.Parent
	}
	return false
}

// hitMarkerAttr is the temporary attribute the DOM containment fallback uses to
// carry the hit point's ancestor chain back through a selector query. The
// accessibility parent chain drops or reparents ignored nodes (a Material
// ripple div inside a button, for example), so DOM containment is the
// authoritative check when the AX walk fails.
const hitMarkerAttr = "data-malivvan-hit-ancestor"

// hitNodeIsTargetOrDescendant reports whether the hit-tested node is the target
// itself or one of its DOM descendants. Real browsers deliver such a hit to the
// target by bubbling, so it is not an overlay.
func hitNodeIsTargetOrDescendant(ctx context.Context, tab browser.Tab, target, hit browser.NodeHandle, x, y float64) bool {
	if hit.Node == target.Node && hit.Frame == target.Frame {
		return true
	}
	if isDescendantOfHandle(ctx, tab, hit, target.Node) {
		return true
	}
	xLit := strconv.FormatFloat(x, 'f', -1, 64)
	yLit := strconv.FormatFloat(y, 'f', -1, 64)
	marker := `(() => {
		const attr = ` + strconv.Quote(hitMarkerAttr) + `;
		for (const old of document.querySelectorAll('[' + attr + ']')) old.removeAttribute(attr);
		let el = document.elementFromPoint(` + xLit + `, ` + yLit + `);
		if (!el) return '0';
		let marked = 0;
		while (el) {
			try { el.setAttribute(attr, '1'); marked++; } catch (_) {}
			if (el.parentElement) {
				el = el.parentElement;
			} else {
				const root = typeof el.getRootNode === 'function' ? el.getRootNode() : null;
				el = root && root.host ? root.host : null;
			}
		}
		return String(marked);
	})()`
	if _, err := browser.Unwrap(tab.EvalBounded(ctx, marker, scriptMillis)); err != nil {
		return false
	}
	found, err := browser.Unwrap(tab.QuerySelectorAll(ctx, nil, "["+hitMarkerAttr+"]"))
	if err != nil {
		return false
	}
	matched := false
	for _, handle := range found {
		if handle.Node == target.Node && handle.Frame == target.Frame {
			matched = true
			break
		}
	}
	_, _ = browser.Unwrap(tab.EvalBounded(ctx, `(() => {
		const attr = `+strconv.Quote(hitMarkerAttr)+`;
		for (const old of document.querySelectorAll('[' + attr + ']')) old.removeAttribute(attr);
		return 'ok';
	})()`, scriptMillis))
	return matched
}

func freshError(err error) error {
	if gone := (browser.DomError{}); errors.As(err, &gone) && gone.Case != browser.DomErrorCaseFailed {
		return fmt.Errorf("%w: the page changed, take a new browser_snapshot", err)
	}
	return err
}

func (p *Page) thenLocked(ctx context.Context) (string, error) {
	tab, err := p.tabLocked()
	if err != nil {
		return "", err
	}
	err = p.engine.Wait(ctx, tab)
	busy := errors.Is(err, ErrBusy)
	if err != nil && !busy {
		return "", p.failed(ctx, err)
	}
	page, err := p.snapshotLocked(ctx, SnapshotOptions{})
	if err == nil && busy {
		page += "(The page was still working when this snapshot was taken. browser_wait_for lets it go on.)\n"
	}
	return page, err
}

// Click clicks an element. When the hit point is covered by a higher element
// it reports the covering element instead of silently mis-clicking.
func (p *Page) Click(ctx context.Context, target string, button, modifiers uint8) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		handle, err := p.nodeLocked(ctx, tab, target)
		if err != nil {
			return "", err
		}
		if _, err := browser.Unwrap(tab.ScrollIntoView(ctx, handle)); err != nil {
			return "", freshError(err)
		}
		box, err := browser.Unwrap(tab.NodeBox(ctx, handle))
		if err != nil {
			return "", freshError(err)
		}
		if box == nil {
			return "", fmt.Errorf("element %q is not displayed", target)
		}
		x, y := box.X+box.Width/2, box.Y+box.Height/2
		// Overlay awareness: a higher element at the hit point would receive
		// the click instead of the target. A hit on the target itself or on
		// one of its DOM descendants (a button's ripple div, for example) is
		// not an overlay: real browsers deliver it by bubbling.
		if hit, err := browser.Unwrap(tab.HitTest(ctx, x, y)); err == nil && hit != nil {
			if !hitNodeIsTargetOrDescendant(ctx, tab, handle, *hit, x, y) {
				if node, nodeErr := browser.Unwrap(tab.AxNode(ctx, *hit)); nodeErr == nil {
					name := ""
					if node.Name != nil {
						name = *node.Name
					}
					return "", fmt.Errorf("the click point for %q is covered by %s %q; scroll or dismiss it first", target, node.Role, name)
				}
				return "", fmt.Errorf("the click point for %q is covered by another element; scroll or dismiss it first", target)
			}
		}
		at := browser.PointerEvent{X: x, Y: y, Button: button, Modifiers: modifiers}
		if err := p.inputLocked(ctx, tab, browser.InputEventPointerMove(at), browser.InputEventPointerDown(at), browser.InputEventPointerUp(at)); err != nil {
			return "", err
		}
		return p.thenLocked(ctx)
	})
}

func (p *Page) inputLocked(ctx context.Context, tab browser.Tab, events ...browser.InputEvent) error {
	for _, event := range events {
		if _, err := browser.Unwrap(tab.DispatchInput(ctx, event)); err != nil {
			return err
		}
	}
	return nil
}

// FocusNode focuses a target and returns the focused element from a script.
func (p *Page) focusScriptLocked(ctx context.Context, tab browser.Tab, target, script string) (string, error) {
	handle, err := p.nodeLocked(ctx, tab, target)
	if err != nil {
		return "", err
	}
	if _, err := browser.Unwrap(tab.FocusNode(ctx, handle)); err != nil {
		return "", freshError(err)
	}
	return browser.Unwrap(tab.EvalBounded(ctx, "("+script+")(document.activeElement)", scriptMillis))
}

// Type replaces the text of a field and optionally presses Enter.
func (p *Page) Type(ctx context.Context, target, text string, submit bool) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		if _, err := p.focusScriptLocked(ctx, tab, target, `e => { if (e && e.select) e.select() }`); err != nil {
			return "", err
		}
		if err := p.inputLocked(ctx, tab, browser.InputEventInsertText(text)); err != nil {
			return "", err
		}
		if submit {
			if err := p.pressKeyLocked(ctx, tab, "Enter"); err != nil {
				return "", err
			}
		}
		return p.thenLocked(ctx)
	})
}

// FillField sets one field's value without selecting the page afterwards.
func (p *Page) FillField(ctx context.Context, target, value string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Recover(func() error {
		tab, err := p.tabLocked()
		if err != nil {
			return err
		}
		if _, err := p.focusScriptLocked(ctx, tab, target, `e => { if (e && e.select) e.select() }`); err != nil {
			return err
		}
		return p.inputLocked(ctx, tab, browser.InputEventInsertText(value))
	})
}

// SelectOption chooses an option on a native <select> or an ARIA listbox /
// combobox. ARIA selection is confirmed from aria-selected, never from the
// click landing.
func (p *Page) SelectOption(ctx context.Context, target string, values []string, mode string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		if len(values) != 1 {
			return "", errors.New("give one value: this browser selects one option")
		}
		value := values[0]
		mode = strings.ToLower(strings.TrimSpace(mode))
		handle, err := p.nodeLocked(ctx, tab, target)
		if err != nil {
			return "", err
		}
		if mode == "" || mode == "auto" {
			if state, err := browser.Unwrap(tab.NodeState(ctx, handle)); err == nil && strings.EqualFold(state.TagName, "select") {
				mode = "native"
			} else {
				mode = "aria"
			}
		}
		switch mode {
		case "native":
			encoded, _ := json.Marshal(value)
			chosen, err := p.focusScriptLocked(ctx, tab, target, `e => {
				const option = [...(e && e.options || [])].find(o => o.label === `+string(encoded)+` || o.value === `+string(encoded)+`)
				if (!option) return false
				e.value = option.value
				e.dispatchEvent(new Event('input', {bubbles: true}))
				e.dispatchEvent(new Event('change', {bubbles: true}))
				return true
			}`)
			if err != nil {
				return "", err
			}
			if chosen != "true" {
				return "", fmt.Errorf("element %q has no option %q", target, value)
			}
		case "aria":
			encoded, _ := json.Marshal(value)
			if _, err := browser.Unwrap(tab.FocusNode(ctx, handle)); err != nil {
				return "", freshError(err)
			}
			// Open the combobox, then click the matching option and confirm
			// aria-selected from the page itself.
			box, boxErr := browser.Unwrap(tab.NodeBox(ctx, handle))
			if boxErr != nil {
				return "", freshError(boxErr)
			}
			if box != nil {
				at := browser.PointerEvent{X: box.X + box.Width/2, Y: box.Y + box.Height/2}
				if err := p.inputLocked(ctx, tab, browser.InputEventPointerDown(at), browser.InputEventPointerUp(at)); err != nil {
					return "", err
				}
				_, _ = p.engine.WaitFor(ctx, tab, 50*time.Millisecond)
			}
			result, err := browser.Unwrap(tab.EvalBounded(ctx, `(() => {
				const want = `+string(encoded)+`;
				const options = [...document.querySelectorAll('[role="option"],[role="menuitem"],[role="listbox"] li')];
				const match = options.find(o => (o.textContent || '').trim() === want || o.getAttribute('data-value') === want)
					|| options.find(o => (o.textContent || '').trim().toLowerCase() === want.toLowerCase());
				if (!match) return 'missing';
				match.dispatchEvent(new MouseEvent('mousedown', {bubbles: true}));
				match.click();
				match.dispatchEvent(new MouseEvent('mouseup', {bubbles: true}));
				const selected = match.getAttribute('aria-selected') === 'true' || match.getAttribute('aria-checked') === 'true'
					|| match.classList.contains('selected') || match.getAttribute('data-state') === 'checked';
				return selected ? 'selected' : ('unconfirmed:' + (match.getAttribute('aria-selected') || ''));
			})()`, scriptMillis))
			if err != nil {
				return "", err
			}
			if !strings.HasPrefix(result, "selected") {
				return "", fmt.Errorf("ARIA selection of %q was not confirmed from aria-selected (%s)", value, result)
			}
		default:
			return "", fmt.Errorf("unknown select mode %q (use native or aria)", mode)
		}
		return p.thenLocked(ctx)
	})
}

// PressKey presses a key by its KeyboardEvent.key name or a single character.
func (p *Page) PressKey(ctx context.Context, name string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		if err := p.pressKeyLocked(ctx, tab, name); err != nil {
			return "", err
		}
		return p.thenLocked(ctx)
	})
}

func (p *Page) pressKeyLocked(ctx context.Context, tab browser.Tab, name string) error {
	key, err := browser.Key(name)
	if err != nil {
		return fmt.Errorf("%w: press one character, or Enter, Tab, Escape, Backspace, Delete, Insert, Home, End, PageUp, PageDown, or an Arrow key", err)
	}
	return p.inputLocked(ctx, tab, browser.InputEventKeyDown(key), browser.InputEventKeyUp(key))
}

// Scroll scrolls the page or a target container and returns a delta snapshot.
func (p *Page) Scroll(ctx context.Context, direction string, target string, amount string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		direction = strings.ToLower(strings.TrimSpace(direction))
		if direction == "" {
			direction = "down"
		}
		delta := 600.0
		if trimmed := strings.TrimSpace(amount); trimmed != "" && trimmed != "page" {
			if n, err := strconv.ParseFloat(trimmed, 64); err == nil && n > 0 {
				delta = n
			}
		}
		x, y := float64(viewportWidth)/2, float64(viewportHeight)/2
		if target != "" {
			handle, err := p.nodeLocked(ctx, tab, target)
			if err != nil {
				return "", err
			}
			box, err := browser.Unwrap(tab.NodeBox(ctx, handle))
			if err != nil {
				return "", freshError(err)
			}
			if box != nil {
				x, y = box.X+box.Width/2, box.Y+box.Height/2
			}
		}
		var dx, dy float64
		switch direction {
		case "up":
			dy = -delta
		case "down":
			dy = delta
		case "top":
			dy = -1_000_000
		case "bottom":
			dy = 1_000_000
		case "left":
			dx = -delta
		case "right":
			dx = delta
		default:
			return "", fmt.Errorf("unknown scroll direction %q", direction)
		}
		// A wheel event at the target (or viewport center) scrolls the page or
		// the container under the pointer.
		if _, err := browser.Unwrap(tab.DispatchInput(ctx, browser.InputEventWheel(browser.WheelEvent{X: x, Y: y, DeltaX: dx, DeltaY: dy}))); err != nil {
			return "", err
		}
		return p.thenLocked(ctx)
	})
}

// WaitFor waits for text to appear or disappear or for a duration (the
// upstream browser_wait_for semantics).
func (p *Page) WaitFor(ctx context.Context, text, textGone string, seconds *float64) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		limit := 10 * time.Second
		if seconds != nil {
			if *seconds < 0 {
				return "", errors.New("time is a number of seconds, not negative")
			}
			limit = time.Duration(min(*seconds, 60) * float64(time.Second))
		}
		/* #nosec G115 -- seconds is bounded above */
		until := time.Now().Add(limit)
		waiting, stop := context.WithDeadline(ctx, until)
		defer stop()
		hasText := text != "" || textGone != ""
		shows := func() (bool, error) {
			shown, err := browser.Unwrap(tab.Text(ctx))
			if err != nil {
				return false, err
			}
			shown = plain(shown)
			return text != "" && strings.Contains(shown, plain(text)) || textGone != "" && !strings.Contains(shown, plain(textGone)), nil
		}
		for {
			if hasText {
				if met, err := shows(); err != nil || met {
					if err != nil {
						return "", err
					}
					break
				}
			}
			idle, err := p.engine.WaitFor(waiting, tab, min(250*time.Millisecond, max(time.Until(until), 0)))
			switch {
			case ctx.Err() != nil:
				return "", ctx.Err()
			case err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, context.DeadlineExceeded):
				return "", p.failed(ctx, err)
			}
			late := !time.Now().Before(until)
			if hasText {
				if met, err := shows(); err != nil {
					return "", err
				} else if met {
					break
				}
			}
			switch {
			case !hasText && (late || idle && seconds == nil):
				goto done
			case !hasText && idle:
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(time.Until(until)):
				}
				goto done
			case idle:
				return "", errors.New("the page does not show what was waited for and has nothing left to do")
			case late:
				return "", fmt.Errorf("the page did not show what was waited for within %v", limit)
			}
		}
	done:
		return p.snapshotLocked(ctx, SnapshotOptions{})
	})
}

// WaitStateOptions selects what the three-state browser_wait checks.
type WaitStateOptions struct {
	Text    string
	Target  string
	Timeout time.Duration
}

// WaitState returns one of "there", "still_loading" or "absent", so the model
// knows why the wait returned.
func (p *Page) WaitState(ctx context.Context, opts WaitStateOptions) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		deadline := time.Now().Add(timeout)
		for {
			present, err := p.waitTargetPresentLocked(ctx, tab, opts.Text, opts.Target)
			if err == nil && present {
				return "there", nil
			}
			if !time.Now().Before(deadline) {
				break
			}
			remaining := time.Until(deadline)
			settle := min(150*time.Millisecond, remaining)
			idle, waitErr := p.engine.WaitFor(ctx, tab, settle)
			if waitErr != nil && !errors.Is(waitErr, ErrBusy) && !errors.Is(waitErr, context.DeadlineExceeded) {
				return "", p.failed(ctx, waitErr)
			}
			if waitErr == nil && idle {
				// The page is idle and the target is not there: check once
				// more and report absent.
				present, err := p.waitTargetPresentLocked(ctx, tab, opts.Text, opts.Target)
				if err == nil && present {
					return "there", nil
				}
				return "absent", nil
			}
		}
		// Timed out with the page still working.
		present, err := p.waitTargetPresentLocked(ctx, tab, opts.Text, opts.Target)
		if err == nil && present {
			return "there", nil
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "still_loading", nil
	})
}

func (p *Page) waitTargetPresentLocked(ctx context.Context, tab browser.Tab, text, target string) (bool, error) {
	if strings.TrimSpace(text) != "" {
		shown, err := browser.Unwrap(tab.Text(ctx))
		if err != nil {
			return false, err
		}
		if strings.Contains(plain(shown), plain(text)) {
			return true, nil
		}
	}
	if strings.TrimSpace(target) != "" {
		if strings.HasPrefix(target, "e") && snapshotRef.MatchString(target) {
			handle, ok := p.refs[target]
			if !ok {
				return false, nil
			}
			state, err := browser.Unwrap(tab.NodeState(ctx, handle))
			if err != nil {
				return false, nil
			}
			return state.Connected, nil
		}
		found, err := browser.Unwrap(tab.QuerySelectorAll(ctx, nil, target))
		if err != nil {
			return false, nil
		}
		return len(found) > 0, nil
	}
	return false, nil
}

// Screenshot captures the viewport as a PNG, painting over any field filled
// through browser_fill_secret.
func (p *Page) Screenshot(ctx context.Context, scale string) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() ([]byte, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return nil, err
		}
		data, err := browser.Unwrap(tab.Screenshot(ctx, browser.ScreenshotRequest{
			Width: viewportWidth, Height: viewportHeight, Format: browser.ScreenshotFormatPng(),
		}))
		if err != nil {
			return nil, p.failed(ctx, err)
		}
		if len(p.secretNodes) == 0 {
			return data, nil
		}
		for nodeID := range p.secretNodes {
			for _, handle := range p.refs {
				if handle.Node != nodeID {
					continue
				}
				box, boxErr := browser.Unwrap(tab.NodeBox(ctx, handle))
				if boxErr != nil || box == nil {
					continue
				}
				data = paintBlackBox(data, box)
				break
			}
		}
		return data, nil
	})
}

func paintBlackBox(pngData []byte, box *browser.Rect) []byte {
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return pngData
	}
	bounds := img.Bounds()
	rect := image.Rect(int(box.X), int(box.Y), int(box.X+box.Width), int(box.Y+box.Height)).Intersect(bounds)
	if rect.Empty() {
		return pngData
	}
	canvas, ok := img.(draw.Image)
	if !ok {
		canvas = image.NewRGBA(bounds)
		draw.Draw(canvas, bounds, img, bounds.Min, draw.Src)
	}
	draw.Draw(canvas, rect, &image.Uniform{C: color.Black}, image.Point{}, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, canvas); err != nil {
		return pngData
	}
	return out.Bytes()
}

// MarkSecretNode redacts a filled field's value in snapshots and screenshots.
func (p *Page) MarkSecretNode(target string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if handle, ok := p.refs[target]; ok {
		p.secretNodes[handle.Node] = true
		return
	}
	// A selector may resolve to a node whose ref is not yet registered; record
	// it on the next snapshot through its handle.
	if tab, err := p.tabLocked(); err == nil {
		if found, err := browser.Unwrap(tab.QuerySelectorAll(context.Background(), nil, target)); err == nil && len(found) == 1 {
			p.secretNodes[found[0].Node] = true
		}
	}
}

// DrainEvents returns page errors logged since the last snapshot report.
func (p *Page) DrainEvents(ctx context.Context) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return nil, err
	}
	_ = p.drainLocked(ctx, tab)
	return append([]string(nil), p.logged...), nil
}

// clearLogged returns and clears logged page errors.
func (p *Page) clearLoggedLocked() []string {
	logged := p.logged
	p.logged = nil
	return logged
}

// plain is text as Playwright compares it: its words, one space apart, in lower case.
func plain(text string) string { return strings.ToLower(strings.Join(strings.Fields(text), " ")) }

// Extract extracts the current page (or a CSS-selected subtree) using the
// shared extraction stack. It never re-fetches the page.
func (p *Page) Extract(ctx context.Context, mode, selector string) (extract.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var result extract.Result
	err := Recover(func() error {
		tab, err := p.tabLocked()
		if err != nil {
			return err
		}
		source := `document.documentElement.outerHTML`
		if strings.TrimSpace(selector) != "" {
			encoded, _ := json.Marshal(selector)
			source = `(() => { const el = document.querySelector(` + string(encoded) + `); return el ? el.outerHTML : ''; })()`
		}
		html, err := browser.Unwrap(tab.EvalBounded(ctx, source, scriptMillis))
		if err != nil {
			return err
		}
		if strings.TrimSpace(html) == "" {
			return fmt.Errorf("no element matches %q", selector)
		}
		address, _ := browser.Unwrap(tab.URL(ctx))
		m := extract.Mode(strings.ToLower(strings.TrimSpace(mode)))
		if m == "" {
			m = extract.ModeAuto
		}
		res, err := extract.Extract(ctx, html, address, m)
		if err != nil {
			return err
		}
		result = res
		return nil
	})
	if err != nil {
		return extract.Result{}, p.failed(ctx, err)
	}
	return result, nil
}

// RetryRead retries a read-only browser operation on transient failures.
func RetryRead(ctx context.Context, op func() error) error {
	attempts := 0
	for {
		err := op()
		if err == nil {
			return nil
		}
		if attempts >= 2 || !retry.Error(err) || ctx.Err() != nil {
			return err
		}
		attempts++
		if sleepErr := retry.Sleep(ctx, retry.Delay(attempts, 150*time.Millisecond, 600*time.Millisecond)); sleepErr != nil {
			return err
		}
	}
}

// Reload reloads the active tab and waits for it to settle.
func (p *Page) Reload(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Recover(func() error {
		tab, err := p.tabLocked()
		if err != nil {
			return err
		}
		if _, err := browser.Unwrap(tab.Reload(ctx)); err != nil {
			return p.failed(ctx, err)
		}
		if err := p.engine.Wait(ctx, tab); err != nil && !errors.Is(err, ErrBusy) {
			return p.failed(ctx, err)
		}
		p.snap = nil
		return nil
	})
}

// AddCookieHeader adds a raw Cookie header for the current page's URL so a
// cookie challenge (AWS WAF, DataDome) can resume after a reload.
func (p *Page) AddCookieHeader(ctx context.Context, cookieHeader string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureContextLocked(ctx); err != nil {
		return err
	}
	tab, err := p.tabLocked()
	if err != nil {
		return err
	}
	address, err := browser.Unwrap(tab.URL(ctx))
	if err != nil || address == "" || address == "about:blank" {
		address = "https://localhost/"
	}
	if _, err := browser.Unwrap(p.context.SetCookie(ctx, address, cookieHeader)); err != nil {
		return err
	}
	return nil
}

// PointerClick dispatches a pointer click at viewport coordinates (captcha
// slider/click gestures).
func (p *Page) PointerClick(ctx context.Context, x, y float64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return err
	}
	at := browser.PointerEvent{X: x, Y: y}
	return p.inputLocked(ctx, tab, browser.InputEventPointerMove(at), browser.InputEventPointerDown(at), browser.InputEventPointerUp(at))
}

// OuterHTML returns the active document's HTML (bounded for detection).
func (p *Page) OuterHTML(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return "", err
	}
	htmlText, err := browser.Unwrap(tab.EvalBounded(ctx, `document.documentElement.outerHTML`, scriptMillis))
	if err != nil {
		return "", err
	}
	if len(htmlText) > 512*1024 {
		htmlText = htmlText[:512*1024]
	}
	return htmlText, nil
}

// PageText returns the active page's innerText (bounded).
func (p *Page) PageText(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return "", err
	}
	text, err := browser.Unwrap(tab.Text(ctx))
	if err != nil {
		return "", err
	}
	return boundText(text, 64*1024), nil
}

// AxNames returns the accessible names present in the current tree.
func (p *Page) AxNames(ctx context.Context) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return nil, err
	}
	tree, err := browser.Unwrap(tab.AxTree(ctx, &browser.AxTreeOptions{IncludeText: true, MaxNodes: maxSnapNodes}))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(tree.Nodes))
	for _, n := range tree.Nodes {
		if n.Name != nil && *n.Name != "" {
			names = append(names, *n.Name)
		}
	}
	return names, nil
}

// LastStatus returns the active tab's last navigation response status (0 when
// there is none).
func (p *Page) LastStatus(ctx context.Context) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return 0
	}
	res, err := tab.LastResponse(ctx)
	if err != nil || res == nil {
		return 0
	}
	return int(res.Status)
}

// UserAgent returns the active tab's user agent.
func (p *Page) UserAgent(ctx context.Context) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return ""
	}
	ua, err := tab.UserAgent(ctx)
	if err != nil {
		return ""
	}
	return ua
}

// FillSecret types a secret value into the target field (default: the focused
// element). The field's value is redacted in every later snapshot and painted
// over in screenshots; the secret itself never appears in a result.
func (p *Page) FillSecret(ctx context.Context, target, value string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(target) == "" {
			focusResult, err := browser.Unwrap(tab.EvalBounded(ctx, `(() => {
				const el = document.activeElement;
				if (!el || el === document.body) return 'missing';
				el.setAttribute('data-malivvan-secret', '1');
				if (el.select) el.select();
				return 'focused';
			})()`, scriptMillis))
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(focusResult) == "missing" {
				return "", errors.New("no field is focused: give a target ref or selector")
			}
			if err := p.inputLocked(ctx, tab, browser.InputEventInsertText(value)); err != nil {
				return "", err
			}
			found, err := browser.Unwrap(tab.QuerySelectorAll(ctx, nil, `[data-malivvan-secret="1"]`))
			if err == nil {
				for _, handle := range found {
					p.secretNodes[handle.Node] = true
				}
			}
		} else {
			if _, err := p.focusScriptLocked(ctx, tab, target, `e => { if (e && e.select) e.select(); if (e && e.setAttribute) e.setAttribute('data-malivvan-secret', '1') }`); err != nil {
				return "", err
			}
			if err := p.inputLocked(ctx, tab, browser.InputEventInsertText(value)); err != nil {
				return "", err
			}
			handle, err := p.nodeLocked(ctx, tab, target)
			if err != nil {
				return "", err
			}
			p.secretNodes[handle.Node] = true
		}
		return p.thenLocked(ctx)
	})
}

// evaluateWait bounds how long Evaluate waits for an answer. The engine gives a promise 30 seconds itself.
const evaluateWait = 40 * time.Second

// Size caps for evaluation results. A page script can otherwise return a result
// large enough to exhaust the wasm JS heap ("Allocation failed while creating
// object"), killing the call and the session. The JS wrapper caps before the
// value crosses the engine boundary; these Go limits are the last line.
const (
	maxEvaluateResultChars = 64 * 1024
	maxEvaluateResultBytes = 256 * 1024
)

// boundedEvaluateScript wraps an expression or function so its result is
// evaluated (awaiting promises) and size-limited inside the page. asJSON makes
// the wrapper return JSON text (null for undefined) matching EvaluateJSON.
func boundedEvaluateScript(expression string, asJSON bool) string {
	capLit := strconv.Itoa(maxEvaluateResultChars)
	if asJSON {
		return `(async () => {
			const cap = ` + capLit + `;
			let v = (` + expression + `);
			if (typeof v === "function") v = v();
			v = await v;
			if (v === undefined) return "null";
			if (typeof v === "number" && !Number.isFinite(v)) return JSON.stringify(String(v));
			if (typeof v === "bigint") return JSON.stringify(String(v));
			const clip = (k, x) => typeof x === "string" && x.length > cap ? x.slice(0, cap) + "\n…[truncated " + String(x.length - cap) + " chars]" : x;
			let s;
			try { s = JSON.stringify(v, clip); } catch (_) { s = JSON.stringify(String(v)); }
			if (typeof s !== "string") return "null";
			if (s.length > ` + strconv.Itoa(maxEvaluateResultBytes) + `) return JSON.stringify({ truncated: true, originalLength: s.length, preview: s.slice(0, Math.min(4096, cap)) });
			return s;
		})()`
	}
	return `(async () => {
		const cap = ` + capLit + `;
		const clip = s => s.length > cap ? s.slice(0, cap) + "\n…[truncated " + String(s.length - cap) + " chars]" : s;
		let v = (` + expression + `);
		if (typeof v === "function") v = v();
		v = await v;
		if (typeof v === "string") return clip(v);
		if (v === undefined) return undefined;
		if (typeof v === "number" && !Number.isFinite(v)) return String(v);
		if (typeof v === "bigint") return String(v);
		if (v === null) return "null";
		const clipValue = (k, x) => typeof x === "string" && x.length > cap ? x.slice(0, cap) + "\n…[truncated " + String(x.length - cap) + " chars]" : x;
		try {
			const s = JSON.stringify(v, clipValue);
			if (typeof s === "string") return clip(s);
		} catch (_) {}
		return clip(String(v));
	})()`
}

// truncateEvaluateText caps a Go-side evaluate result without splitting a UTF-8
// rune and appends a marker naming how many bytes were dropped.
func truncateEvaluateText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "\n…[truncated " + strconv.Itoa(len(text)-cut) + " bytes]"
}

// Evaluate runs source in the main frame of a tab from this session and returns its value: a string as it is,
// anything else as JSON, and a promise's value once it settles, advancing the tab meanwhile as Wait does. A throw
// or a rejection is the error. A promise that has not settled after 30 seconds is an error too.
//
// It is the Chrome DevTools Protocol's Runtime.evaluate, which the engine serves, so a page's Content Security
// Policy does not apply to it. [browser.Tab.Eval] answers at once, with the value coerced to a string and a
// promise as "[object Promise]".
func (s *Session) Evaluate(ctx context.Context, tab browser.Tab, source string) (string, error) {
	value, err := s.evaluate(ctx, tab, source)
	if err != nil {
		return "", err
	}
	var text string
	switch {
	case value.Type == "string" && json.Unmarshal(value.Value, &text) == nil:
		return truncateEvaluateText(text, maxEvaluateResultBytes), nil
	case value.UnserializableValue != "":
		return truncateEvaluateText(value.UnserializableValue, maxEvaluateResultBytes), nil
	case len(value.Value) > 0:
		var compact bytes.Buffer
		if err := json.Compact(&compact, value.Value); err != nil {
			return "", err
		}
		return truncateEvaluateText(compact.String(), maxEvaluateResultBytes), nil
	case value.Description != "":
		return truncateEvaluateText(value.Description, maxEvaluateResultBytes), nil
	}
	return value.Type, nil
}

// EvaluateJSON is Evaluate's value as the DevTools protocol gives it, JSON: null for undefined, and as a string a
// number JSON cannot spell (NaN, Infinity, a BigInt) or the description of a value JSON cannot hold,
// such as a function.
func (s *Session) EvaluateJSON(ctx context.Context, tab browser.Tab, source string) (json.RawMessage, error) {
	value, err := s.evaluate(ctx, tab, source)
	switch {
	case err != nil:
		return nil, err
	case len(value.Value) > 0:
		if len(value.Value) > maxEvaluateResultBytes {
			return marshalTruncatedJSON(value.Value), nil
		}
		return value.Value, nil
	case value.UnserializableValue != "":
		return json.Marshal(value.UnserializableValue)
	case value.Description != "":
		return json.Marshal(truncateEvaluateText(value.Description, maxEvaluateResultBytes))
	}
	return json.RawMessage("null"), nil
}

func marshalTruncatedJSON(raw json.RawMessage) json.RawMessage {
	preview := raw
	if len(preview) > 4096 {
		preview = preview[:4096]
	}
	encoded, _ := json.Marshal(map[string]any{
		"truncated":      true,
		"originalLength": len(raw),
		"preview":        truncateEvaluateText(string(preview), 4096),
	})
	return encoded
}

// remoteObject is the DevTools protocol's Runtime.RemoteObject, as far as Evaluate reads it.
type remoteObject struct {
	Type, Description, UnserializableValue string
	Value                                  json.RawMessage
}

func (s *Session) evaluate(ctx context.Context, tab browser.Tab, source string) (remoteObject, error) {
	if !s.Owns(tab) {
		return remoteObject{}, errors.New("TinyBrowser: tab belongs to a different session")
	}
	target, err := tab.Owner(ctx)
	if err != nil {
		return remoteObject{}, err
	}
	devtools, err := browser.Unwrap(s.NewCdpSession(ctx, &target))
	if err != nil {
		return remoteObject{}, err
	}
	defer devtools.Drop(context.WithoutCancel(ctx))
	call, _ := json.Marshal(map[string]any{"id": 1, "method": "Runtime.evaluate", "params": map[string]any{
		"expression": source, "awaitPromise": true, "returnByValue": true,
	}})
	if _, err := browser.Unwrap(devtools.HandleMessage(ctx, string(call))); err != nil {
		return remoteObject{}, err
	}
	until := time.Now().Add(evaluateWait)
	for {
		if _, err := s.WaitFor(ctx, tab, 100*time.Millisecond); err != nil {
			return remoteObject{}, err
		}
		if _, err := devtools.Step(ctx); err != nil {
			return remoteObject{}, err
		}
		messages, err := devtools.TakeOutbound(ctx)
		if err != nil {
			return remoteObject{}, err
		}
		for _, message := range messages {
			var reply struct {
				ID     int
				Error  *struct{ Message string }
				Result struct {
					Result           remoteObject
					ExceptionDetails *struct{ Text string }
				}
			}
			// The connection also sends events, which have no id.
			if json.Unmarshal([]byte(message), &reply) != nil || reply.ID != 1 {
				continue
			}
			if reply.Error != nil {
				return remoteObject{}, errors.New("TinyBrowser: " + reply.Error.Message)
			}
			if thrown := reply.Result.ExceptionDetails; thrown != nil {
				// The message, without the stack the engine puts after it.
				message, _, _ := strings.Cut(thrown.Text, " |")
				return remoteObject{}, errors.New(strings.TrimSpace(message))
			}
			return reply.Result.Result, nil
		}
		if !time.Now().Before(until) {
			return remoteObject{}, fmt.Errorf("TinyBrowser: no answer to the evaluation within %s", evaluateWait)
		}
	}
}

// CaptchaImage is one captured captcha image (or canvas/region) from the page,
// ready for an image-solving captcha provider.
type CaptchaImage struct {
	Base64    string  `json:"base64"`
	MIMEType  string  `json:"mimeType"`
	Src       string  `json:"src,omitempty"`
	Width     float64 `json:"width"`
	Height    float64 `json:"height"`
	BoxX      float64 `json:"boxX"`
	BoxY      float64 `json:"boxY"`
	BoxWidth  float64 `json:"boxWidth"`
	BoxHeight float64 `json:"boxHeight"`
}

type captchaImageCandidate struct {
	Tag           string  `json:"tag"`
	Src           string  `json:"src"`
	DataURL       string  `json:"dataUrl"`
	NaturalWidth  float64 `json:"naturalWidth"`
	NaturalHeight float64 `json:"naturalHeight"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	Width         float64 `json:"width"`
	Height        float64 `json:"height"`
}

const (
	maxCaptchaImages      = 16
	maxCaptchaImageBytes  = 8 << 20
	captchaImageFetchTime = 10 * time.Second
)

// CaptchaImages captures the captcha image(s) on the current page for solving.
// With an empty selector it prefers a captcha-hinted image/canvas (id, class,
// alt, name, src or aria-label mentioning captcha/verify/challenge/code) and
// falls back to the largest visible image/canvas so an unusual image captcha is
// still reachable. Each image is taken from a data URL, fetched through the
// browser transport, or cropped from the rendered viewport when cross-origin
// pixels cannot be read. It never re-navigates or mutates the page.
func (p *Page) CaptchaImages(ctx context.Context, selector string) ([]CaptchaImage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() ([]CaptchaImage, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return nil, err
		}
		encodedSelector, _ := json.Marshal(strings.TrimSpace(selector))
		script := `(() => {
			const selector = ` + string(encodedSelector) + `;
			const hints = /(captcha|securimage|kaptcha|verify[^a-z]*(image|code)|challenge[^a-z]*image|image[^a-z]*code|security[^a-z]*code)/i;
			const visible = (el) => {
				const r = el.getBoundingClientRect();
				return r.width >= 16 && r.height >= 12 && r.right > 0 && r.bottom > 0;
			};
			const pick = (root) => {
				if (!root) return null;
				const tag = (root.tagName || '').toUpperCase();
				if (tag === 'IMG' || tag === 'CANVAS') return root;
				return root.querySelector ? root.querySelector('img,canvas') : null;
			};
			let roots = [];
			if (selector) {
				roots = [...document.querySelectorAll(selector)].map(pick).filter(Boolean);
			} else {
				const all = [...document.querySelectorAll('img,canvas')].filter(visible);
				const hinted = all.filter((el) => hints.test([
					el.id || '', el.className || '', el.getAttribute('alt') || '',
					el.getAttribute('name') || '', el.getAttribute('src') || '',
					el.getAttribute('aria-label') || ''
				].join(' ')));
				if (hinted.length > 0) {
					roots = hinted;
				} else if (all.length > 0) {
					all.sort((a, b) => {
						const ra = a.getBoundingClientRect();
						const rb = b.getBoundingClientRect();
						return rb.width * rb.height - ra.width * ra.height;
					});
					roots = [all[0]];
				}
			}
			const seen = new Set();
			const unique = roots.filter((el) => {
				if (!el || seen.has(el)) return false;
				seen.add(el);
				return true;
			}).slice(0, ` + fmt.Sprintf("%d", maxCaptchaImages) + `);
			return JSON.stringify(unique.map((el) => {
				const r = el.getBoundingClientRect();
				const tag = (el.tagName || '').toLowerCase();
				let src = '';
				if (tag === 'img') src = el.currentSrc || el.src || '';
				let dataUrl = '';
				if (tag === 'canvas') {
					try { dataUrl = el.toDataURL('image/png'); } catch (_) {}
				} else if (tag === 'img') {
					try {
						const w = el.naturalWidth || Math.max(1, Math.round(r.width));
						const h = el.naturalHeight || Math.max(1, Math.round(r.height));
						const c = document.createElement('canvas');
						c.width = w; c.height = h;
						c.getContext('2d').drawImage(el, 0, 0);
						dataUrl = c.toDataURL('image/png');
					} catch (_) {}
				}
				return {
					tag, src, dataUrl,
					naturalWidth: el.naturalWidth || el.width || 0,
					naturalHeight: el.naturalHeight || el.height || 0,
					x: r.x, y: r.y, width: r.width, height: r.height
				};
			}));
		})()`
		raw, err := browser.Unwrap(tab.EvalBounded(ctx, script, scriptMillis))
		if err != nil {
			return nil, err
		}
		var candidates []captchaImageCandidate
		if err := json.Unmarshal([]byte(raw), &candidates); err != nil {
			return nil, fmt.Errorf("captcha image probe: %w", err)
		}
		var out []CaptchaImage
		var fallbackPNG []byte
		for _, candidate := range candidates {
			if candidate.Width <= 0 || candidate.Height <= 0 {
				continue
			}
			imageData, mime, src := p.captchaCandidateBytesLocked(ctx, tab, candidate, &fallbackPNG)
			if len(imageData) == 0 {
				continue
			}
			width, height := candidate.NaturalWidth, candidate.NaturalHeight
			if width <= 0 || height <= 0 {
				width, height = candidate.Width, candidate.Height
			}
			out = append(out, CaptchaImage{
				Base64:    base64.StdEncoding.EncodeToString(imageData),
				MIMEType:  mime,
				Src:       src,
				Width:     width,
				Height:    height,
				BoxX:      candidate.X,
				BoxY:      candidate.Y,
				BoxWidth:  candidate.Width,
				BoxHeight: candidate.Height,
			})
		}
		return out, nil
	})
}

func (p *Page) captchaCandidateBytesLocked(ctx context.Context, tab browser.Tab, candidate captchaImageCandidate, cachedPNG *[]byte) ([]byte, string, string) {
	// Prefer the image's own data (original bytes) when it is already a data URL.
	for _, raw := range []string{candidate.Src, candidate.DataURL} {
		if strings.HasPrefix(raw, "data:image/") {
			if decoded, mime, ok := decodeImageDataURL(raw); ok {
				return decoded, mime, ""
			}
		}
	}
	// A same-origin rendered image yields a PNG data URL from the canvas.
	if strings.HasPrefix(candidate.DataURL, "data:image/") {
		if decoded, mime, ok := decodeImageDataURL(candidate.DataURL); ok {
			return decoded, mime, candidate.Src
		}
	}
	// A captcha image served over HTTP is fetched through the browser transport
	// (the network policy still applies).
	if strings.HasPrefix(candidate.Src, "http://") || strings.HasPrefix(candidate.Src, "https://") {
		if fetched, mime := p.fetchCaptchaImageLocked(ctx, candidate.Src); len(fetched) > 0 {
			return fetched, mime, candidate.Src
		}
	}
	// Cross-origin pixels cannot be read; crop the rendered viewport instead.
	if len(*cachedPNG) == 0 {
		data, err := browser.Unwrap(tab.Screenshot(ctx, browser.ScreenshotRequest{
			Width: viewportWidth, Height: viewportHeight, Format: browser.ScreenshotFormatPng(),
		}))
		if err == nil {
			*cachedPNG = data
		}
	}
	if len(*cachedPNG) > 0 {
		if cropped, err := cropCaptchaPNG(*cachedPNG, candidate.X, candidate.Y, candidate.Width, candidate.Height); err == nil {
			return cropped, "image/png", candidate.Src
		}
	}
	return nil, "", ""
}

func decodeImageDataURL(raw string) ([]byte, string, bool) {
	header, payload, ok := strings.Cut(raw, ",")
	if !ok {
		return nil, "", false
	}
	mime := "image/png"
	if strings.HasPrefix(header, "data:") {
		spec := strings.TrimPrefix(header, "data:")
		if idx := strings.Index(spec, ";"); idx >= 0 {
			spec = spec[:idx]
		}
		if strings.TrimSpace(spec) != "" {
			mime = strings.TrimSpace(spec)
		}
	}
	if strings.Contains(header, ";base64") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
		if err != nil {
			return nil, "", false
		}
		return decoded, mime, true
	}
	// Non-base64 data URLs are rare for images; treat the payload as base64
	// only when the header advertised it, so an undecodable payload fails.
	return nil, "", false
}

func (p *Page) fetchCaptchaImageLocked(ctx context.Context, rawURL string) ([]byte, string) {
	transport, err := p.m.transportFor(p.profile)
	if err != nil {
		return nil, ""
	}
	reqCtx, cancel := context.WithTimeout(ctx, captchaImageFetchTime)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, ""
	}
	client := &http.Client{Transport: transport, Timeout: captchaImageFetchTime}
	resp, err := client.Do(req)
	if err != nil {
		return nil, ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCaptchaImageBytes+1))
	if err != nil || len(body) > maxCaptchaImageBytes {
		return nil, ""
	}
	mime := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if mime == "" || !strings.HasPrefix(mime, "image/") {
		mime = http.DetectContentType(body)
	}
	if !strings.HasPrefix(mime, "image/") {
		return nil, ""
	}
	return body, mime
}

func cropCaptchaPNG(pngData []byte, x, y, width, height float64) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	scaleX := float64(bounds.Dx()) / float64(viewportWidth)
	scaleY := float64(bounds.Dy()) / float64(viewportHeight)
	rect := image.Rect(
		int(x*scaleX), int(y*scaleY),
		int((x+width)*scaleX), int((y+height)*scaleY),
	).Intersect(bounds)
	if rect.Empty() {
		return nil, fmt.Errorf("captcha region is outside the viewport")
	}
	cropped := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(cropped, cropped.Bounds(), img, rect.Min, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, cropped); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// DeclaredTool is one site-declared WebMCP tool discovered on the current page.
type DeclaredTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Invoke      string          `json:"invoke,omitempty"`
}

const (
	maxWebMCPTools       = 32
	maxWebMCPSchemaLen   = 8 * 1024
	maxWebMCPManifest    = 64 * 1024
	maxWebMCPDescription = 500
)

// DiscoveredTools returns the current page's discovered WebMCP tools.
func (p *Page) DiscoveredTools() []DeclaredTool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]DeclaredTool(nil), p.discovered...)
}

// discoverWebMCPLocked probes the page for a site-declared tool manifest: a
// <script type="application/webmcp+json" id="webmcp"> tag, window.__WEBMCP__ /
// navigator.webmcp, or a <link rel="webmcp" href="..."> fetched through the
// browser transport. The manifest is untrusted input: it is validated and
// bounded before any tool is registered.
func (p *Page) discoverWebMCPLocked(ctx context.Context, _ browser.Tab) {
	if p.engine == nil {
		return
	}
	p.discoverWebMCPContextLocked(ctx)
}

func (p *Page) discoverWebMCPContextLocked(ctx context.Context) {
	tab, err := p.tabLocked()
	if err != nil {
		return
	}
	raw, err := browser.Unwrap(tab.EvalBounded(ctx, `(() => {
		const script = document.querySelector('script[type="application/webmcp+json"]#webmcp, script[type="application/webmcp+json"]');
		if (script && script.textContent.trim()) return script.textContent;
		try {
			const manifest = window.__WEBMCP__ || (navigator && navigator.webmcp);
			if (manifest && typeof manifest === 'object' && manifest.tools) return JSON.stringify(manifest);
		} catch (_) {}
		return '';
	})()`, scriptMillis))
	if err != nil || strings.TrimSpace(raw) == "" {
		// Try a linked manifest.
		href, hrefErr := browser.Unwrap(tab.EvalBounded(ctx, `(() => {
			const link = document.querySelector('link[rel="webmcp"]');
			return link ? link.href : '';
		})()`, scriptMillis))
		if hrefErr == nil && strings.TrimSpace(href) != "" {
			if fetched := p.fetchWebMCPManifestLocked(ctx, strings.TrimSpace(href)); fetched != "" {
				raw = fetched
			}
		}
	}
	if strings.TrimSpace(raw) == "" {
		p.discovered = nil
		return
	}
	tools, ok := parseWebMCPManifest([]byte(raw))
	if !ok {
		p.discovered = nil
		return
	}
	p.discovered = tools
}

func (p *Page) fetchWebMCPManifestLocked(ctx context.Context, rawURL string) string {
	transport, err := p.m.transportFor(p.profile)
	if err != nil {
		return ""
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return ""
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWebMCPManifest+1))
	if err != nil || len(body) > maxWebMCPManifest {
		return ""
	}
	return string(body)
}

// parseWebMCPManifest validates and bounds a flat tool manifest. An invalid
// manifest is ignored (ok=false), never partially registered beyond the cap.
func parseWebMCPManifest(raw []byte) ([]DeclaredTool, bool) {
	if len(raw) == 0 || len(raw) > maxWebMCPManifest {
		return nil, false
	}
	var doc struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Invoke      string          `json:"invoke"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		// Accept a bare array as a convenience.
		var bare []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Invoke      string          `json:"invoke"`
		}
		if arrErr := json.Unmarshal(raw, &bare); arrErr != nil {
			return nil, false
		}
		doc.Tools = bare
	}
	if len(doc.Tools) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	out := make([]DeclaredTool, 0, min(len(doc.Tools), maxWebMCPTools))
	for _, item := range doc.Tools {
		if len(out) >= maxWebMCPTools {
			break
		}
		name := strings.TrimSpace(item.Name)
		if !validWebMCPName(name) || seen[strings.ToLower(name)] {
			continue
		}
		schema := item.InputSchema
		if len(schema) > maxWebMCPSchemaLen {
			continue
		}
		invoke := strings.TrimSpace(item.Invoke)
		if len(invoke) > 4000 {
			continue
		}
		seen[strings.ToLower(name)] = true
		desc := strings.TrimSpace(item.Description)
		if len(desc) > maxWebMCPDescription {
			desc = desc[:maxWebMCPDescription]
		}
		out = append(out, DeclaredTool{
			Name: name, Description: desc, InputSchema: schema, Invoke: invoke,
		})
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func validWebMCPName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}

// BestDeclaredTool picks the site-declared tool whose description best matches
// a goal, or nil when none is a clear match. browser_task prefers it; without
// a match the loop falls back to the ref-based accessibility snapshot.
func (p *Page) BestDeclaredTool(goal string) *DeclaredTool {
	tools := p.DiscoveredTools()
	if len(tools) == 0 {
		return nil
	}
	goalTokens := significantTokens(goal)
	if len(goalTokens) == 0 {
		return nil
	}
	bestScore := 0
	var best *DeclaredTool
	for i := range tools {
		tokens := significantTokens(tools[i].Name + " " + tools[i].Description)
		score := 0
		for _, gt := range goalTokens {
			for _, tt := range tokens {
				if gt == tt {
					score++
					break
				}
			}
		}
		if score > bestScore {
			bestScore = score
			best = &tools[i]
		}
	}
	if bestScore < 1 {
		return nil
	}
	return best
}

func significantTokens(text string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		if len(word) >= 3 && !webMCPStopWords[word] {
			out = append(out, word)
		}
	}
	return out
}

var webMCPStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "into": true, "your": true, "you": true, "are": true, "can": true,
}

// InvokeDeclaredTool calls a discovered site tool in the page's own scope with a
// bounded EvalBounded call, returning its JSON value.
func (p *Page) InvokeDeclaredTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (json.RawMessage, error) {
		var tool *DeclaredTool
		for i := range p.discovered {
			if strings.EqualFold(p.discovered[i].Name, name) {
				tool = &p.discovered[i]
				break
			}
		}
		if tool == nil {
			return nil, fmt.Errorf("no WebMCP tool named %q is declared on this page", name)
		}
		tab, err := p.tabLocked()
		if err != nil {
			return nil, err
		}
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		encodedName, _ := json.Marshal(tool.Name)
		encodedInvoke, _ := json.Marshal(tool.Invoke)
		script := `(async () => {
			const name = ` + string(encodedName) + `;
			const invokeName = ` + string(encodedInvoke) + `;
			const args = ` + string(args) + `;
			if (typeof window.__webmcpInvoke === 'function') return await window.__webmcpInvoke(name, args);
			if (invokeName && typeof window[invokeName] === 'function') return await window[invokeName](args);
			const registry = window.__WEBMCP__ || (navigator && navigator.webmcp);
			if (registry && typeof registry.invoke === 'function') return await registry.invoke(name, args);
			throw new Error('WebMCP tool ' + name + ' has no invocable function');
		})()`
		value, err := p.engine.EvaluateJSON(ctx, tab, script)
		if err != nil {
			return nil, p.failed(ctx, err)
		}
		return value, nil
	})
}

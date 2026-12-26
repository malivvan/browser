package browser

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	browser "github.com/malivvan/browser/bindings"
)

// ElementTarget locates one element without a snapshot ref: a CSS selector, an
// accessibility role plus accessible name, or text (an element whose accessible
// name contains it). Exactly one form is meaningful per target. Stored scripts
// use these, never per-snapshot refs.
type ElementTarget struct {
	CSS  string `json:"css,omitempty"`
	Role string `json:"role,omitempty"`
	Name string `json:"name,omitempty"`
	Text string `json:"text,omitempty"`
}

// ResolveTarget resolves target to a ref in the page's current ref table,
// ready for the next Click/Type/Fill/Select/Scroll call. A CSS target goes
// through nodeLocked, which prefers the single visible candidate among hidden
// duplicates; role+name and text targets search the accessibility tree with
// the same visibility preference. The returned ref is valid only until the
// next snapshot and is never stored in a script.
func (p *Page) ResolveTarget(ctx context.Context, target ElementTarget) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		tab, err := p.tabLocked()
		if err != nil {
			return "", err
		}
		css := strings.TrimSpace(target.CSS)
		if css != "" {
			handle, err := p.nodeLocked(ctx, tab, css)
			if err != nil {
				return "", err
			}
			return p.registerRefLocked(handle), nil
		}
		role := strings.ToLower(strings.TrimSpace(target.Role))
		name := plain(target.Name)
		text := plain(target.Text)
		if role == "" && name == "" && text == "" {
			return "", fmt.Errorf("element target needs css, role+name, or text")
		}
		tree, err := browser.Unwrap(tab.AxTree(ctx, &browser.AxTreeOptions{IncludeText: true, MaxNodes: maxSnapNodes}))
		if err != nil {
			return "", freshError(err)
		}
		var exact, partial []browser.NodeHandle
		for _, n := range tree.Nodes {
			if n.Ignored {
				continue
			}
			nodeName := ""
			if n.Name != nil {
				nodeName = *n.Name
			}
			got := plain(nodeName)
			if name != "" || (role != "" && text == "") {
				if role != "" && !strings.EqualFold(n.Role, role) {
					continue
				}
				if name == "" {
					if nodeName != "" {
						exact = append(exact, n.Handle)
					} else {
						partial = append(partial, n.Handle)
					}
					continue
				}
				if got == name {
					exact = append(exact, n.Handle)
				} else if strings.Contains(got, name) {
					partial = append(partial, n.Handle)
				}
				continue
			}
			if n.Role == "StaticText" || nodeName == "" {
				continue
			}
			if role != "" && !strings.EqualFold(n.Role, role) {
				continue
			}
			if got == text {
				exact = append(exact, n.Handle)
			} else if strings.Contains(got, text) {
				partial = append(partial, n.Handle)
			}
		}
		matches := exact
		if len(matches) == 0 {
			matches = partial
		}
		if len(matches) == 0 {
			return "", fmt.Errorf("no element matches target (css=%q role=%q name=%q text=%q): take a fresh snapshot and check the selector", css, target.Role, target.Name, target.Text)
		}
		if len(matches) == 1 {
			return p.registerRefLocked(matches[0]), nil
		}
		visible := make([]browser.NodeHandle, 0, len(matches))
		for _, handle := range matches {
			if nodeIsVisible(ctx, tab, handle) {
				visible = append(visible, handle)
			}
		}
		switch len(visible) {
		case 1:
			return p.registerRefLocked(visible[0]), nil
		case 0:
			return "", fmt.Errorf("%d elements match target but none is visible: add a distinguishing attribute", len(matches))
		default:
			return "", fmt.Errorf("%d visible elements match target: add a distinguishing attribute", len(visible))
		}
	})
}

func (p *Page) registerRefLocked(handle browser.NodeHandle) string {
	ref := "e" + strconv.FormatUint(handle.Node, 10)
	p.refs[ref] = handle
	return ref
}

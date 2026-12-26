package browser

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/andybalholm/cascadia"
	browser "github.com/malivvan/browser/bindings"
	"golang.org/x/net/html"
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

// ValidateSelector parses a CSS selector with cascadia so the query surface
// accepts exactly the selector grammar the DOM projection uses.
func ValidateSelector(selector string) error {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return fmt.Errorf("selector is required")
	}
	if _, err := cascadia.ParseGroup(selector); err != nil {
		return fmt.Errorf("invalid selector %q: %w", selector, err)
	}
	return nil
}

// CascadiaMatchCount parses an HTML document and counts the elements a CSS
// selector matches using cascadia. It is the pure selector engine seam used by
// tests and the ambiguity helper.
func CascadiaMatchCount(htmlText, selector string) (int, error) {
	group, err := cascadia.ParseGroup(strings.TrimSpace(selector))
	if err != nil {
		return 0, err
	}
	doc, err := html.Parse(strings.NewReader(htmlText))
	if err != nil {
		return 0, err
	}
	total := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode && group.Match(n) {
			total++
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return total, nil
}

// Match is one element matched by browser_find.
type Match struct {
	Ref      string `json:"ref"`
	Role     string `json:"role,omitempty"`
	Name     string `json:"name,omitempty"`
	Hint     string `json:"hint,omitempty"`
	Selector string `json:"selector,omitempty"`
}

// Find returns the matched elements' refs, accessible names and ambiguity
// hints. It never returns raw nodes or query results; browser_evaluate is the
// escape hatch for anything more exotic.
func (p *Page) Find(ctx context.Context, selector string) ([]Match, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() ([]Match, error) {
		selector = strings.TrimSpace(selector)
		if err := ValidateSelector(selector); err != nil {
			return nil, err
		}
		tab, err := p.tabLocked()
		if err != nil {
			return nil, err
		}
		found, err := browser.Unwrap(tab.QuerySelectorAll(ctx, nil, selector))
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			return nil, nil
		}
		matches := make([]Match, 0, len(found))
		byKey := map[string][]int{}
		for _, handle := range found {
			ref := "e" + strconv.FormatUint(handle.Node, 10)
			p.refs[ref] = handle
			node, nodeErr := browser.Unwrap(tab.AxNode(ctx, handle))
			if nodeErr != nil {
				matches = append(matches, Match{Ref: ref, Selector: selector})
				continue
			}
			name := ""
			if node.Name != nil {
				name = *node.Name
			}
			match := Match{Ref: ref, Role: node.Role, Name: name, Selector: selector}
			matches = append(matches, match)
			key := node.Role + "\x00" + name
			if name != "" {
				byKey[key] = append(byKey[key], len(matches)-1)
			}
		}
		// Duplicate accessible names get a distinguishing hint so the agent can
		// act without a second round-trip.
		keys := make([]string, 0, len(byKey))
		for key := range byKey {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			indexes := byKey[key]
			if len(indexes) < 2 {
				continue
			}
			for order, idx := range indexes {
				handle := p.refs[matches[idx].Ref]
				matches[idx].Hint = p.selectorHintLocked(ctx, tab, handle, order+1)
			}
		}
		return matches, nil
	})
}

// FindSummary renders matches as one bounded line per element.
func FindSummary(matches []Match, selector string) string {
	if len(matches) == 0 {
		return fmt.Sprintf("no elements match %q", selector)
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		line := fmt.Sprintf("- %s [ref=%s]", m.Role, m.Ref)
		if m.Name != "" {
			line += fmt.Sprintf(" %q", m.Name)
		}
		if m.Hint != "" {
			line += " [path=" + m.Hint + "]"
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

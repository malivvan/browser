package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	browser "github.com/malivvan/browser/bindings"
	"github.com/malivvan/browser/extract"
)

// SnapshotOptions controls one snapshot render.
type SnapshotOptions struct {
	// Target is a snapshot ref or CSS selector; the snapshot covers that
	// element's subtree alone. Mutually exclusive with Selector.
	Target string
	// Selector projects the snapshot onto elements matching a CSS selector
	// (with their ancestors), still carrying refs into the full tree.
	Selector string
	// Full returns the whole tree instead of a decoupled delta.
	Full bool
	// Outline collapses navigation/footers to counts and appends a page excerpt.
	Outline bool
	// Verbose restores the uncompacted tree (full text, long lists, duplicate
	// live regions and repeated sibling structures). The default is compact.
	Verbose bool
}

type snapshotState struct {
	hashes   map[uint64]uint64
	selector string
	target   string
	url      string
	title    string
	verbose  bool
}

// Snapshot returns the current page's snapshot text. It serializes on the page
// mutex and wraps the engine in panic recovery.
func (p *Page) Snapshot(ctx context.Context, opts SnapshotOptions) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		if strings.TrimSpace(opts.Target) != "" && strings.TrimSpace(opts.Selector) != "" {
			return "", fmt.Errorf("target and selector are mutually exclusive")
		}
		text, err := p.snapshotLocked(ctx, opts)
		if err != nil {
			return "", p.failed(ctx, err)
		}
		return text, nil
	})
}

type nodeRender struct {
	id          uint64
	role        string
	name        string
	line        string
	transparent bool
	depth       int
}

func (p *Page) snapshotLocked(ctx context.Context, opts SnapshotOptions) (string, error) {
	tab, err := p.tabLocked()
	if err != nil {
		return "", err
	}
	p.settleLayoutLocked(ctx, tab)
	if sel := strings.TrimSpace(opts.Selector); sel != "" {
		if err := ValidateSelector(sel); err != nil {
			return "", err
		}
	}
	title, err := browser.Unwrap(tab.Title(ctx))
	if err != nil {
		return "", freshError(err)
	}
	address, err := browser.Unwrap(tab.URL(ctx))
	if err != nil {
		return "", freshError(err)
	}
	var root *browser.NodeHandle
	if strings.TrimSpace(opts.Target) != "" {
		handle, err := p.nodeLocked(ctx, tab, opts.Target)
		if err != nil {
			return "", err
		}
		root = &handle
	}
	allowed, matched := map[uint64]bool{}, map[uint64]bool{}
	if sel := strings.TrimSpace(opts.Selector); sel != "" {
		found, err := browser.Unwrap(tab.QuerySelectorAll(ctx, nil, sel))
		if err != nil {
			return "", err
		}
		if len(found) == 0 {
			return "", fmt.Errorf("no elements match %q", sel)
		}
		for _, handle := range found {
			matched[handle.Node] = true
		}
	}

	tree, err := browser.Unwrap(tab.AxTree(ctx, &browser.AxTreeOptions{
		Root: root, IncludeText: true, MaxNodes: maxSnapNodes,
	}))
	if err != nil {
		return "", freshError(err)
	}
	// drain page events and refused hosts into the report.
	_ = p.drainLocked(ctx, tab)
	if refused := p.engine.Refused(); len(refused) > 0 {
		p.logLocked("Not loaded: the page asked for hosts this browser may not reach: " + strings.Join(refused, ", "))
	}
	logged := p.clearLoggedLocked()

	nodes := make(map[uint64]browser.AxNode, len(tree.Nodes))
	for _, n := range tree.Nodes {
		nodes[n.Handle.Node] = n
	}
	// Selector projection keeps ancestors and the matched elements' own
	// subtrees so matched elements render in place with their content.
	if len(matched) > 0 {
		var markDescendants func(id uint64)
		markDescendants = func(id uint64) {
			allowed[id] = true
			n, ok := nodes[id]
			if !ok {
				return
			}
			for _, c := range n.Children {
				markDescendants(c.Node)
			}
		}
		for id := range matched {
			markDescendants(id)
			cur := id
			for steps := 0; steps < 64; steps++ {
				allowed[cur] = true
				n, ok := nodes[cur]
				if !ok || n.Parent == nil {
					break
				}
				cur = n.Parent.Node
			}
		}
	}

	// Register refs for every node in the tree (refs stay stable across deltas
	// and selector projections). A full-page snapshot replaces the ref table.
	newRefs := map[string]browser.NodeHandle{}
	if root == nil && len(matched) == 0 {
		p.refs = map[string]browser.NodeHandle{}
	}
	for _, n := range tree.Nodes {
		ref := "e" + strconv.FormatUint(n.Handle.Node, 10)
		newRefs[ref] = n.Handle
		if _, exists := p.refs[ref]; !exists {
			p.refs[ref] = n.Handle
		}
	}
	if root == nil && len(matched) == 0 {
		p.refs = newRefs
	}

	// Build one rendered line per node, with secret redaction and ambiguity
	// hints for duplicate accessible names. Compact mode clips long text and
	// values here; the structural compaction (live echoes, repeated siblings,
	// long lists) happens in buildSnapshotPlan below.
	compact := !opts.Verbose
	renders := make(map[uint64]*nodeRender, len(nodes))
	duplicates := map[string][]uint64{}
	for id, n := range nodes {
		name := ""
		if n.Name != nil {
			name = *n.Name
		}
		transparent := n.Ignored || n.Role == "RootWebArea" || ((n.Role == "generic" || n.Role == "none") && name == "")
		line := ""
		if !transparent {
			line = p.renderLineLocked(ctx, tab, n, name, compact)
		}
		renders[id] = &nodeRender{id: id, role: n.Role, name: name, line: line, transparent: transparent}
		if !transparent && name != "" && n.Role != "StaticText" {
			key := n.Role + "\x00" + name
			duplicates[key] = append(duplicates[key], id)
		}
	}
	// Duplicate accessible names get a distinguishing hint without a second
	// round-trip.
	for _, ids := range duplicates {
		if len(ids) < 2 {
			continue
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for i, id := range ids {
			if r, ok := renders[id]; ok {
				hint := p.selectorHintLocked(ctx, tab, nodes[id].Handle, i+1)
				if hint != "" {
					r.line += " [path=" + hint + "]"
				}
			}
		}
	}

	// Build the compact traversal and content hashes. Selector projections are
	// not structurally compacted so every matched element stays visible.
	plan := buildSnapshotPlan(nodes, renders, tree.Root, compact && len(matched) == 0)

	// Compute deltas against the last snapshot when neither full nor a
	// scoped projection was requested. A URL or title change means the SPA
	// moved to another step, so rebuild the full tree instead of a stale delta.
	selector := strings.TrimSpace(opts.Selector)
	useDelta := !opts.Full && !opts.Outline && opts.Target == "" && p.snap != nil &&
		p.snap.selector == selector && p.snap.target == opts.Target && p.snap.verbose == opts.Verbose &&
		p.snap.url == address && p.snap.title == title
	changed := map[uint64]bool{}
	hasChanged := map[uint64]bool{}
	removed := 0
	if useDelta {
		for id, hash := range plan.hashes {
			oldHash, existed := p.snap.hashes[id]
			if !existed || oldHash != hash {
				changed[id] = true
			}
		}
		for id := range p.snap.hashes {
			if _, ok := plan.hashes[id]; !ok {
				removed++
			}
		}
		if removed > 0 && tree.Root != nil {
			changed[tree.Root.Node] = true
		}
		// A change propagates to ancestors so a branch renders with its path.
		for id := range changed {
			cur := id
			for steps := 0; steps < 64; steps++ {
				hasChanged[cur] = true
				changed[cur] = true
				n, ok := nodes[cur]
				if !ok || n.Parent == nil {
					break
				}
				cur = n.Parent.Node
			}
		}
	}

	newState := func() *snapshotState {
		return &snapshotState{hashes: plan.hashes, selector: selector, target: opts.Target, url: address, title: title, verbose: opts.Verbose}
	}

	var out strings.Builder
	fmt.Fprintf(&out, "Page: %s\nAddress: %s\n", title, address)
	if tree.Root == nil {
		out.WriteString("(empty accessibility tree)\n")
		p.snap = newState()
		return p.finishSnapshotLocked(&out, logged, nil, title, address)
	}

	if useDelta {
		if len(changed) == 0 && removed == 0 {
			out.WriteString("(no changes since the last snapshot)\n")
			p.snap = newState()
			return p.finishSnapshotLocked(&out, logged, nil, title, address)
		}
		elided := 0
		var renderDelta func(id uint64, depth int, suffix string)
		renderDelta = func(id uint64, depth int, suffix string) {
			if plan.dropped[id] {
				return
			}
			if _, ok := nodes[id]; !ok {
				return
			}
			if len(matched) > 0 && !allowed[id] {
				return
			}
			r := renders[id]
			if r.transparent && !matched[id] {
				depth--
			}
			if !hasChanged[id] {
				elided += countPlanRendered(plan, renders, id)
				return
			}
			if r.line != "" || matched[id] {
				line := r.line
				if line == "" {
					line = "- " + r.role + " [ref=e" + strconv.FormatUint(id, 10) + "]"
				}
				fmt.Fprintf(&out, "%s%s%s\n", strings.Repeat("  ", depth), line, suffix)
			}
			for _, item := range plan.items[id] {
				if item.synthetic != "" {
					fmt.Fprintf(&out, "%s%s\n", strings.Repeat("  ", depth+1), item.synthetic)
					continue
				}
				if len(matched) > 0 && !allowed[item.id] {
					continue
				}
				if !hasChanged[item.id] {
					elided += countPlanRendered(plan, renders, item.id)
					continue
				}
				renderDelta(item.id, depth+1, item.suffix)
			}
		}
		renderDelta(tree.Root.Node, 0, "")
		if removed > 0 {
			fmt.Fprintf(&out, "(- %d elements removed since the last snapshot)\n", removed)
		}
		if elided > 0 {
			fmt.Fprintf(&out, "(… %d unchanged elements …)\n", elided)
		}
		p.snap = newState()
		return p.finishSnapshotLocked(&out, logged, nil, title, address)
	}

	// Full / outline / selector render.
	var renderFull func(id uint64, depth int, suffix string)
	renderFull = func(id uint64, depth int, suffix string) {
		if plan.dropped[id] {
			return
		}
		n, ok := nodes[id]
		if !ok {
			return
		}
		if len(matched) > 0 && !allowed[id] {
			return
		}
		r := renders[id]
		if opts.Outline && isOutlineCollapsible(n.Role) {
			count := countLinksAndButtons(nodes, id)
			fmt.Fprintf(&out, "%s[%s: %d links]\n", strings.Repeat("  ", depth), n.Role, count)
			return
		}
		if r.transparent && !matched[id] {
			depth--
		} else if r.line != "" || matched[id] {
			line := r.line
			if line == "" {
				// A matched element whose AX line was transparent still shows in
				// a selector projection.
				line = "- " + r.role + " [ref=e" + strconv.FormatUint(id, 10) + "]"
			}
			fmt.Fprintf(&out, "%s%s%s\n", strings.Repeat("  ", depth), line, suffix)
		}
		for _, item := range plan.items[id] {
			if item.synthetic != "" {
				fmt.Fprintf(&out, "%s%s\n", strings.Repeat("  ", depth+1), item.synthetic)
				continue
			}
			if len(matched) > 0 && !allowed[item.id] {
				continue
			}
			renderFull(item.id, depth+1, item.suffix)
		}
	}
	renderFull(tree.Root.Node, 0, "")
	if tree.Truncated {
		fmt.Fprintf(&out, "(The snapshot stops here, at %d elements, and the page has more. Take the snapshot of one element, by its ref or by a selector such as main, to read what it holds.)\n", maxSnapNodes)
	}
	if opts.Outline {
		if text, err := browser.Unwrap(tab.Text(ctx)); err == nil {
			if excerpt := strings.TrimSpace(plain(text)); excerpt != "" {
				fmt.Fprintf(&out, "Excerpt: %s\n", boundText(excerpt, 400))
			}
		}
	}
	p.snap = newState()
	return p.finishSnapshotLocked(&out, logged, nil, title, address)
}

// settleLayoutLocked gives a soft (SPA) transition a chance to finish before
// the accessibility tree is built. React/Angular steps often mount their new
// section after a requestAnimationFrame/microtask with zero-size rects until
// layout runs; without pumping the frame and forcing a reflow the snapshot can
// show the previous step's fields. Errors are ignored: a page that cannot be
// evaluated still gets its tree built.
func (p *Page) settleLayoutLocked(ctx context.Context, tab browser.Tab) {
	const settleScript = `(() => {
		const root = document.documentElement;
		const body = document.body;
		let size = 0;
		if (root) size += root.offsetWidth + root.offsetHeight;
		if (body) size += body.offsetWidth + body.offsetHeight;
		if (typeof requestAnimationFrame === 'function') {
			requestAnimationFrame(() => {
				if (document.body) void document.body.offsetHeight;
			});
		}
		if (typeof queueMicrotask === 'function') queueMicrotask(() => {});
		return String(size);
	})()`
	_, _ = browser.Unwrap(tab.EvalBounded(ctx, settleScript, scriptMillis))
	if p.engine != nil {
		// Runs queued rAF/microtask/MutationObserver/ResizeObserver callbacks
		// (and any timer that is already due) without blocking on future work.
		_, _ = p.engine.WaitFor(ctx, tab, 16*time.Millisecond)
	}
	_, _ = browser.Unwrap(tab.EvalBounded(ctx, `(() => {
		const body = document.body;
		const root = document.documentElement;
		return String((body ? body.offsetWidth + body.offsetHeight : 0) + (root ? root.offsetWidth + root.offsetHeight : 0));
	})()`, scriptMillis))
}

func (p *Page) renderLineLocked(ctx context.Context, tab browser.Tab, n browser.AxNode, name string, compact bool) string {
	if compact {
		if n.Role == "StaticText" {
			name = clipCompactText(name, compactTextLimit)
		} else {
			name = clipCompactText(name, compactNameLimit)
		}
	}
	if n.Role == "StaticText" {
		return "- text: " + name
	}
	var b strings.Builder
	b.WriteString("- ")
	b.WriteString(n.Role)
	if name != "" {
		fmt.Fprintf(&b, " %q", name)
	}
	for _, prop := range n.Properties {
		if flag, ok := prop.Value.Flag(); ok && flag && prop.Name != "focusable" {
			fmt.Fprintf(&b, " [%s]", prop.Name)
		} else if text, ok := prop.Value.Text(); ok {
			fmt.Fprintf(&b, " [%s=%s]", prop.Name, text)
		} else if integer, ok := prop.Value.Integer(); ok {
			fmt.Fprintf(&b, " [%s=%d]", prop.Name, integer)
		}
	}
	b.WriteString(" [ref=e")
	b.WriteString(strconv.FormatUint(n.Handle.Node, 10))
	b.WriteByte(']')
	if p.secretNodes[n.Handle.Node] {
		b.WriteString(": ••••")
	} else if n.Value != nil && *n.Value != "" {
		value := strings.Join(strings.Fields(*n.Value), " ")
		if compact {
			value = clipCompactText(value, compactValueLimit)
		}
		b.WriteString(": ")
		b.WriteString(value)
	}
	return b.String()
}

func (p *Page) selectorHintLocked(ctx context.Context, tab browser.Tab, handle browser.NodeHandle, occurrence int) string {
	tag := ""
	if state, err := browser.Unwrap(tab.NodeState(ctx, handle)); err == nil {
		tag = strings.ToLower(strings.TrimSpace(state.TagName))
	}
	attrs := map[string]string{}
	if raw, err := browser.Unwrap(tab.NodeAttributes(ctx, handle)); err == nil {
		for _, pair := range raw {
			attrs[strings.ToLower(pair.F0)] = pair.F1
		}
	}
	if id := strings.TrimSpace(attrs["id"]); id != "" {
		return "#" + id
	}
	if tag == "" {
		tag = "element"
	}
	for _, key := range []string{"name", "data-testid", "aria-label", "placeholder", "type", "role"} {
		if value := strings.TrimSpace(attrs[key]); value != "" {
			return tag + `[` + key + `="` + sanitizeHint(value) + `"]`
		}
	}
	if occurrence > 0 {
		return tag + ":nth-of-type(" + strconv.Itoa(occurrence) + ")"
	}
	return tag
}

func sanitizeHint(value string) string {
	value = strings.ReplaceAll(value, `"`, `'`)
	if len(value) > 60 {
		value = value[:60]
	}
	return value
}

func countRenderedSubtree(nodes map[uint64]browser.AxNode, renders map[uint64]*nodeRender, id uint64) int {
	n, ok := nodes[id]
	if !ok {
		return 0
	}
	count := 0
	if renders[id].line != "" {
		count++
	}
	for _, c := range n.Children {
		count += countRenderedSubtree(nodes, renders, c.Node)
	}
	return count
}

func countLinksAndButtons(nodes map[uint64]browser.AxNode, id uint64) int {
	n, ok := nodes[id]
	if !ok {
		return 0
	}
	count := 0
	if n.Role == "link" || n.Role == "button" {
		count++
	}
	for _, c := range n.Children {
		count += countLinksAndButtons(nodes, c.Node)
	}
	return count
}

func isOutlineCollapsible(role string) bool {
	switch role {
	case "navigation", "banner", "contentinfo", "complementary":
		return true
	default:
		return false
	}
}

// finishSnapshotLocked appends the extract block, outline excerpt, page errors
// and refused-host notices to the snapshot body.
func (p *Page) finishSnapshotLocked(out *strings.Builder, logged []string, _ map[uint64]string, title, address string) (string, error) {
	block := p.extractBlockLocked(title, address)
	if block != "" {
		if !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
		out.WriteString(block)
		out.WriteByte('\n')
	}
	if len(logged) > 0 {
		out.WriteString(strings.Join(logged, "\n"))
		out.WriteByte('\n')
	}
	return out.String(), nil
}

func (p *Page) extractBlockLocked(title, address string) string {
	tab, err := p.tabLocked()
	if err != nil {
		return ""
	}
	outer := p.snapshotOuterHTMLLocked(tab)
	var parts []string
	if strings.TrimSpace(outer) != "" {
		if data, err := extract.StructuredFromHTML(outer, address); err == nil {
			parts = append(parts, formatStructuredSummary(data, title))
		}
	}
	if len(p.discovered) > 0 {
		var tools []string
		for _, tool := range p.discovered {
			if len(tools) >= 8 {
				break
			}
			desc := tool.Description
			if len(desc) > 60 {
				desc = desc[:60] + "…"
			}
			tools = append(tools, tool.Name+" — "+desc)
		}
		parts = append(parts, "WebMCP tools: "+strings.Join(tools, "; "))
	}
	block := strings.TrimSpace(strings.Join(parts, " | "))
	if len(block) > 1200 {
		block = block[:1200] + "…"
	}
	if block == "" {
		return ""
	}
	return "Extract: " + block
}

func (p *Page) snapshotOuterHTMLLocked(tab browser.Tab) string {
	html, err := browser.Unwrap(tab.EvalBounded(context.Background(), `document.documentElement.outerHTML`, scriptMillis))
	if err != nil {
		return ""
	}
	// Bound the DOM fed to the structured scanner.
	if len(html) > 512*1024 {
		html = html[:512*1024]
	}
	return html
}

func formatStructuredSummary(data extract.StructuredData, fallbackTitle string) string {
	title := data.Title
	if title == "" {
		title = fallbackTitle
	}
	var parts []string
	if title != "" {
		parts = append(parts, fmt.Sprintf("title=%q", truncateSummary(title, 120)))
	}
	if len(data.HeadingCounts) > 0 {
		var keys []string
		for k := range data.HeadingCounts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var counts []string
		for _, k := range keys {
			counts = append(counts, fmt.Sprintf("%s=%d", k, data.HeadingCounts[k]))
		}
		parts = append(parts, "headings("+strings.Join(counts, ",")+")")
	}
	if len(data.Forms) > 0 {
		var formParts []string
		for i, form := range data.Forms {
			if i >= 3 {
				break
			}
			var fields []string
			for _, field := range form.Fields {
				if field.Name != "" {
					fields = append(fields, field.Name)
				} else if field.Type != "" {
					fields = append(fields, field.Type)
				}
			}
			formParts = append(formParts, fmt.Sprintf("%s %s", form.Method, strings.Join(fields, ",")))
		}
		parts = append(parts, fmt.Sprintf("forms=%d(%s)", len(data.Forms), strings.Join(formParts, "; ")))
	}
	if len(data.Tables) > 0 {
		var tables []string
		for i, table := range data.Tables {
			if i >= 3 {
				break
			}
			tables = append(tables, fmt.Sprintf("%dx%d", table.Rows, table.Cols))
		}
		parts = append(parts, "tables="+strings.Join(tables, ","))
	}
	if data.LinkCount > 0 {
		parts = append(parts, fmt.Sprintf("links=%d", data.LinkCount))
	}
	return strings.Join(parts, "; ")
}

func truncateSummary(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// StructuredExtractBlock returns a compact structured JSON block for the
// current page (truncated), used by callers that want only the observation.
func (p *Page) StructuredExtractBlock(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab, err := p.tabLocked()
	if err != nil {
		return "", err
	}
	outer := p.snapshotOuterHTMLLocked(tab)
	data, err := extract.StructuredFromHTML(outer, "")
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(data)
	if len(raw) > 4000 {
		raw = raw[:4000]
	}
	return string(raw), nil
}

// SnapshotBaseline is an opaque snapshot state captured before a batch of
// actions, so the batch can return one delta from the pre-batch state.
type SnapshotBaseline struct {
	state *snapshotState
}

// SnapshotBaseline captures the current delta baseline.
func (p *Page) SnapshotBaseline() SnapshotBaseline {
	if p == nil {
		return SnapshotBaseline{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return SnapshotBaseline{state: p.snap}
}

// DeltaFromBaseline returns a delta snapshot relative to a captured baseline.
func (p *Page) DeltaFromBaseline(ctx context.Context, baseline SnapshotBaseline) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (string, error) {
		if baseline.state == nil {
			return p.snapshotLocked(ctx, SnapshotOptions{Full: true})
		}
		p.snap = baseline.state
		return p.snapshotLocked(ctx, SnapshotOptions{})
	})
}

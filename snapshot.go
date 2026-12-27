package browser

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"regexp"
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
	// One live DOM node must have one AX entry, and nodes removed by an SPA
	// re-render must not linger in the tree: drop entries not reachable from
	// the returned root and duplicate child links. Without this a stale or
	// repeated handle stays in p.refs and can be acted on as a ghost node.
	if tree.Root != nil {
		if _, ok := nodes[tree.Root.Node]; ok {
			reachable := make(map[uint64]bool, len(nodes))
			var mark func(id uint64)
			mark = func(id uint64) {
				if reachable[id] {
					return
				}
				n, ok := nodes[id]
				if !ok {
					return
				}
				reachable[id] = true
				for _, child := range n.Children {
					mark(child.Node)
				}
			}
			mark(tree.Root.Node)
			for id := range nodes {
				if !reachable[id] {
					delete(nodes, id)
				}
			}
		}
	}
	for id, n := range nodes {
		seen := make(map[uint64]bool, len(n.Children))
		children := make([]browser.NodeHandle, 0, len(n.Children))
		for _, child := range n.Children {
			if _, ok := nodes[child.Node]; !ok || seen[child.Node] {
				continue
			}
			seen[child.Node] = true
			children = append(children, child)
		}
		n.Children = children
		nodes[id] = n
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
	for _, n := range nodes {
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

// Compact snapshot constants. The default snapshot is compact because the
// companion model reads it; verbose mode restores the full text.
const (
	compactTextLimit  = 120
	compactNameLimit  = 200
	compactValueLimit = 120
	compactListLimit  = 8
)

var (
	snapshotRefPattern  = regexp.MustCompile(`\s*\[ref=e[0-9]+\]`)
	snapshotPathPattern = regexp.MustCompile(`\s*\[path=[^\]]*\]`)
)

// renderItem is one child entry in a snapshot plan. A synthetic entry is a
// compact rendering line such as "... (+12 items)"; suffix carries a repeat
// count such as " (×5)".
type renderItem struct {
	id        uint64
	suffix    string
	synthetic string
}

// snapshotPlan is the compacted tree traversal plus content hashes used for
// delta snapshots. The hash of a node covers its own rendered line, its item
// suffix and its serialized descendants, so an unchanged subtree is never
// re-emitted even when an ancestor changed.
type snapshotPlan struct {
	items   map[uint64][]renderItem
	hashes  map[uint64]uint64
	dropped map[uint64]bool
}

func buildSnapshotPlan(nodes map[uint64]browser.AxNode, renders map[uint64]*nodeRender, root *browser.NodeHandle, compact bool) *snapshotPlan {
	plan := &snapshotPlan{
		items:   map[uint64][]renderItem{},
		hashes:  map[uint64]uint64{},
		dropped: map[uint64]bool{},
	}
	if root == nil {
		return plan
	}

	sigMemo := map[uint64]string{}
	var signature func(id uint64) string
	signature = func(id uint64) string {
		if existing, ok := sigMemo[id]; ok {
			return existing
		}
		n, ok := nodes[id]
		if !ok {
			return ""
		}
		var b strings.Builder
		if r := renders[id]; r != nil {
			b.WriteString(stripSnapshotHints(r.line))
		}
		b.WriteByte(0)
		if n.Value != nil {
			b.WriteString(*n.Value)
		}
		b.WriteByte(0)
		for _, child := range n.Children {
			if _, ok := renders[child.Node]; !ok {
				continue
			}
			b.WriteString(signature(child.Node))
			b.WriteByte(1)
		}
		value := b.String()
		sigMemo[id] = value
		return value
	}

	actionableMemo := map[uint64]bool{}
	var actionable func(id uint64) bool
	actionable = func(id uint64) bool {
		if existing, ok := actionableMemo[id]; ok {
			return existing
		}
		n, ok := nodes[id]
		if !ok {
			actionableMemo[id] = false
			return false
		}
		result := isActionableRole(n.Role)
		if !result {
			for _, child := range n.Children {
				if actionable(child.Node) {
					result = true
					break
				}
			}
		}
		actionableMemo[id] = result
		return result
	}

	contentMemo := map[uint64]bool{}
	var hasContent func(id uint64) bool
	hasContent = func(id uint64) bool {
		if existing, ok := contentMemo[id]; ok {
			return existing
		}
		result := false
		if r := renders[id]; r != nil && r.line != "" {
			result = true
		}
		if !result {
			if n, ok := nodes[id]; ok {
				for _, child := range n.Children {
					if hasContent(child.Node) {
						result = true
						break
					}
				}
			}
		}
		contentMemo[id] = result
		return result
	}

	if compact {
		var markDropped func(uint64)
		markDropped = func(id uint64) {
			plan.dropped[id] = true
			if n, ok := nodes[id]; ok {
				for _, child := range n.Children {
					markDropped(child.Node)
				}
			}
		}
		var subtreeText func(id uint64) string
		subtreeText = func(id uint64) string {
			n, ok := nodes[id]
			if !ok {
				return ""
			}
			var b strings.Builder
			if r := renders[id]; r != nil && r.name != "" {
				b.WriteString(r.name)
				b.WriteByte(' ')
			}
			if n.Value != nil && *n.Value != "" {
				b.WriteString(*n.Value)
				b.WriteByte(' ')
			}
			for _, child := range n.Children {
				b.WriteString(subtreeText(child.Node))
				b.WriteByte(' ')
			}
			return b.String()
		}
		var collectNonLive func(id uint64)
		type liveCandidate struct {
			id   uint64
			text string
		}
		var liveCandidates []liveCandidate
		var nonLive strings.Builder
		collectNonLive = func(id uint64) {
			n, ok := nodes[id]
			if !ok {
				return
			}
			if isLiveRegionNode(n) {
				if text := normalizeSnapshotText(subtreeText(id)); text != "" {
					liveCandidates = append(liveCandidates, liveCandidate{id: id, text: text})
				}
				return
			}
			if r := renders[id]; r != nil && r.name != "" {
				nonLive.WriteString(normalizeSnapshotText(r.name))
				nonLive.WriteByte(' ')
			}
			if n.Value != nil && *n.Value != "" {
				nonLive.WriteString(normalizeSnapshotText(*n.Value))
				nonLive.WriteByte(' ')
			}
			for _, child := range n.Children {
				collectNonLive(child.Node)
			}
		}
		collectNonLive(root.Node)
		nonLiveBlob := nonLive.String()
		seenLive := map[string]bool{}
		for _, candidate := range liveCandidates {
			if len(candidate.text) >= 2 && strings.Contains(nonLiveBlob, candidate.text) {
				markDropped(candidate.id)
				continue
			}
			if seenLive[candidate.text] {
				markDropped(candidate.id)
				continue
			}
			seenLive[candidate.text] = true
		}
	}

	var build func(id uint64)
	build = func(id uint64) {
		if _, done := plan.items[id]; done {
			return
		}
		n, ok := nodes[id]
		if !ok {
			plan.items[id] = nil
			return
		}
		raw := n.Children
		var out []renderItem
		for i := 0; i < len(raw); {
			childID := raw[i].Node
			if _, ok := nodes[childID]; !ok {
				i++
				continue
			}
			if plan.dropped[childID] {
				i++
				continue
			}
			count := 1
			if compact && !actionable(childID) && hasContent(childID) {
				childSig := signature(childID)
				for i+count < len(raw) {
					nextID := raw[i+count].Node
					if _, ok := nodes[nextID]; !ok {
						break
					}
					if plan.dropped[nextID] || actionable(nextID) || !hasContent(nextID) || signature(nextID) != childSig {
						break
					}
					count++
				}
			}
			suffix := ""
			if count > 1 {
				suffix = fmt.Sprintf(" (×%d)", count)
			}
			out = append(out, renderItem{id: childID, suffix: suffix})
			i += count
		}
		if compact {
			out = collapseSnapshotLists(out, renders, actionable)
		}
		plan.items[id] = out
		for _, item := range out {
			if item.id != 0 && item.synthetic == "" {
				build(item.id)
			}
		}
	}
	build(root.Node)

	// Content hash bottom-up, carrying each item's suffix into the hash so a
	// repeat-count change marks the branch changed too.
	var hashNode func(id uint64, suffix string) uint64
	hashNode = func(id uint64, suffix string) uint64 {
		if existing, ok := plan.hashes[id]; ok {
			return existing
		}
		h := fnv.New64a()
		if r := renders[id]; r != nil {
			_, _ = h.Write([]byte(r.line))
		}
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(suffix))
		_, _ = h.Write([]byte{0})
		for _, item := range plan.items[id] {
			if item.synthetic != "" {
				_, _ = h.Write([]byte{2})
				_, _ = h.Write([]byte(item.synthetic))
				_, _ = h.Write([]byte{0})
				continue
			}
			childHash := hashNode(item.id, item.suffix)
			var buf [8]byte
			binary.LittleEndian.PutUint64(buf[:], childHash)
			_, _ = h.Write(buf[:])
			_, _ = h.Write([]byte(item.suffix))
			_, _ = h.Write([]byte{0})
		}
		sum := h.Sum64()
		plan.hashes[id] = sum
		return sum
	}
	hashNode(root.Node, "")
	return plan
}

func collapseSnapshotLists(items []renderItem, renders map[uint64]*nodeRender, actionable func(uint64) bool) []renderItem {
	if len(items) <= compactListLimit {
		return items
	}
	out := make([]renderItem, 0, len(items))
	for i := 0; i < len(items); {
		item := items[i]
		if item.synthetic != "" || actionable(item.id) {
			out = append(out, item)
			i++
			continue
		}
		r := renders[item.id]
		if r == nil || r.line == "" || r.role == "" {
			out = append(out, item)
			i++
			continue
		}
		j := i + 1
		for j < len(items) {
			next := items[j]
			if next.synthetic != "" || actionable(next.id) {
				break
			}
			nr := renders[next.id]
			if nr == nil || nr.line == "" || nr.role != r.role {
				break
			}
			j++
		}
		if j-i > compactListLimit {
			out = append(out, items[i:i+compactListLimit]...)
			out = append(out, renderItem{synthetic: fmt.Sprintf("... (+%d items)", (j-i)-compactListLimit)})
			i = j
			continue
		}
		out = append(out, items[i:j]...)
		i = j
	}
	return out
}

func stripSnapshotHints(line string) string {
	line = snapshotRefPattern.ReplaceAllString(line, "")
	return snapshotPathPattern.ReplaceAllString(line, "")
}

func normalizeSnapshotText(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

func isActionableRole(role string) bool {
	switch role {
	case "button", "link", "textbox", "searchbox", "checkbox", "radio", "combobox",
		"listbox", "option", "menuitem", "menuitemcheckbox", "menuitemradio", "tab",
		"switch", "slider", "spinbutton", "treeitem", "gridcell":
		return true
	default:
		return false
	}
}

func isLiveRegionNode(n browser.AxNode) bool {
	switch n.Role {
	case "status", "alert", "log", "marquee", "timer":
		return true
	}
	for _, prop := range n.Properties {
		if prop.Name != "live" {
			continue
		}
		if text, ok := prop.Value.Text(); ok && text != "" && !strings.EqualFold(text, "off") {
			return true
		}
	}
	return false
}

// countPlanRendered counts the rendered lines in one planned subtree (not
// counting synthetic markers) so delta elision reports a useful number.
func countPlanRendered(plan *snapshotPlan, renders map[uint64]*nodeRender, id uint64) int {
	if plan.dropped[id] {
		return 0
	}
	count := 0
	if r := renders[id]; r != nil && r.line != "" {
		count++
	}
	for _, item := range plan.items[id] {
		if item.synthetic != "" {
			continue
		}
		count += countPlanRendered(plan, renders, item.id)
	}
	return count
}

// clipCompactText trims text to limit runes and appends an ellipsis.
func clipCompactText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

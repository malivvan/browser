package browser

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"

	browser "github.com/malivvan/browser/bindings"
)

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

package dom

import (
	"testing"
)

func buildTestElement() *VElement {
	root := NewVElement("div")
	root.SetAttribute("id", "root")
	root.SetAttribute("class", "container")

	p := NewVElement("p")
	p.SetAttribute("style", "display: none")
	p.AppendChild(NewVText("Hello <world>"))
	root.AppendChild(p)

	a := NewVElement("a")
	a.SetAttribute("href", "/docs")
	a.AppendChild(NewVText("Documentation link"))
	root.AppendChild(a)

	hidden := NewVElement("span")
	hidden.SetAttribute("aria-hidden", "true")
	root.AppendChild(hidden)

	hiddenAttr := NewVElement("span")
	hiddenAttr.SetAttribute("hidden", "")
	root.AppendChild(hiddenAttr)

	visible := NewVElement("section")
	visible.AppendChild(NewVText("Visible text"))
	root.AppendChild(visible)
	return root
}

func TestVNodeBasics(t *testing.T) {
	text := NewVText("hi")
	if text.Type() != TextNode {
		t.Errorf("text type = %q", text.Type())
	}
	if !IsVText(text) || IsVElement(text) {
		t.Error("VText type checks wrong")
	}
	if v, ok := AsVText(text); !ok || v.TextContent != "hi" {
		t.Errorf("AsVText = %v, %v", v, ok)
	}
	if _, ok := AsVElement(text); ok {
		t.Error("AsVElement should reject text")
	}
	if IsVText(nil) || IsVElement(nil) {
		t.Error("nil node checks should be false")
	}

	parent := NewVElement("div")
	text.SetParent(parent)
	if text.Parent() != parent {
		t.Error("SetParent/Parent mismatch")
	}
	text.SetReadabilityData(&ReadabilityData{ContentScore: 4})
	if data := text.GetReadabilityData(); data == nil || data.ContentScore != 4 {
		t.Errorf("readability data = %+v", data)
	}

	el := NewVElement("section")
	if el.Type() != ElementNode {
		t.Errorf("element type = %q", el.Type())
	}
	if !IsVElement(el) || IsVText(el) {
		t.Error("VElement type checks wrong")
	}
	if v, ok := AsVElement(el); !ok || v != el {
		t.Errorf("AsVElement = %v, %v", v, ok)
	}

	el.SetAttribute("id", "main")
	el.SetAttribute("class", "content")
	if el.ID() != "main" || el.ClassName() != "content" {
		t.Errorf("ID/Class = %q/%q", el.ID(), el.ClassName())
	}
	if !el.HasAttribute("id") || el.HasAttribute("missing") {
		t.Error("HasAttribute wrong")
	}
	if el.GetAttribute("id") != "main" {
		t.Errorf("GetAttribute = %q", el.GetAttribute("id"))
	}

	child := NewVText("child")
	el.AppendChild(child)
	if child.Parent() != el || len(el.Children) != 1 {
		t.Errorf("AppendChild did not attach child")
	}

	doc := NewVDocument(el, el)
	if doc.DocumentElement != el || doc.Body != el {
		t.Errorf("NewVDocument = %+v", doc)
	}
}

func TestDOMQueriesAndVisibility(t *testing.T) {
	root := buildTestElement()

	if got := len(GetElementsByTagName(root, "*")); got != 6 {
		t.Errorf("wildcard count = %d, want 6", got)
	}
	if got := GetElementsByTagName(root, "P"); len(got) != 1 || got[0].TagName != "p" {
		t.Errorf("case-insensitive tag query = %v", got)
	}
	if got := len(GetElementsByTagNames(root, []string{"A", "span"})); got != 3 {
		t.Errorf("multi-tag query = %d, want 3", got)
	}

	for _, el := range GetElementsByTagName(root, "*") {
		switch {
		case el.TagName == "p", el.TagName == "span":
			if IsProbablyVisible(el) {
				t.Errorf("<%s> should be hidden: %v", el.TagName, el.Attributes)
			}
		default:
			if !IsProbablyVisible(el) {
				t.Errorf("<%s> should be visible", el.TagName)
			}
		}
	}

	// GetNodeAncestors from deepest paragraph.
	p := GetElementsByTagName(root, "p")[0]
	ancestors := GetNodeAncestors(p, 0)
	if len(ancestors) != 1 || ancestors[0] != root {
		t.Errorf("ancestors = %v", ancestors)
	}
	if got := GetNodeAncestors(root, 0); len(got) != 0 {
		t.Errorf("root should have no ancestors, got %d", len(got))
	}

	if CreateElement("SPAN").TagName != "span" {
		t.Error("CreateElement should lowercase")
	}
	if CreateTextNode("x").TextContent != "x" {
		t.Error("CreateTextNode content mismatch")
	}

	// HasAncestorTag with an element, a text node and nil.
	if !HasAncestorTag(p, "DIV", 0) {
		t.Error("p should have div ancestor (case-insensitive)")
	}
	// A deeper chain exercises the maxDepth limit.
	grandparent := NewVElement("div")
	parent := NewVElement("div")
	grandparent.AppendChild(parent)
	child := NewVElement("span")
	parent.AppendChild(child)
	if !HasAncestorTag(child, "div", 2) {
		t.Error("child should find div ancestor within depth 2")
	}
	if HasAncestorTag(child, "section", 0) {
		t.Error("child should not find a section ancestor")
	}
	deep := NewVElement("code")
	parent.AppendChild(deep)
	mid := NewVElement("b")
	parent.AppendChild(mid)
	_ = deep
	if HasAncestorTag(p, "main", 0) {
		t.Error("p should not have main ancestor")
	}
	if !HasAncestorTag(p.Children[0], "div", 0) {
		t.Error("text node should see div ancestor")
	}
	if HasAncestorTag(nil, "div", 0) {
		t.Error("nil node should not have ancestors")
	}
	detached := NewVElement("span")
	if HasAncestorTag(detached, "div", 0) {
		t.Error("detached node should not have ancestors")
	}
}

func TestGetInnerTextAndDensities(t *testing.T) {
	root := buildTestElement()
	if got := GetInnerText(root, false); got == "" {
		t.Error("empty inner text")
	}
	if got := GetInnerText(NewVText("  padded  "), false); got != "padded" {
		t.Errorf("text node inner text = %q", got)
	}
	spaced := NewVElement("div")
	spaced.AppendChild(NewVText("a   b"))
	if got := GetInnerText(spaced, true); got != "a b" {
		t.Errorf("normalized inner text = %q", got)
	}

	if density := GetLinkDensity(root); density <= 0 || density > 1 {
		t.Errorf("link density = %v", density)
	}
	if density := GetLinkDensity(NewVElement("div")); density != 0 {
		t.Errorf("empty link density = %v", density)
	}
	if density := GetTextDensity(root); density <= 0 {
		t.Errorf("text density = %v", density)
	}
	if density := GetTextDensity(NewVElement("div")); density != 0 {
		t.Errorf("empty text density = %v", density)
	}
	leaf := NewVElement("p")
	leaf.AppendChild(NewVText("hello"))
	if density := GetTextDensity(leaf); density != 5 {
		t.Errorf("leaf text density = %v, want 5", density)
	}
}

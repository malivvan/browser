package readability

import (
	"strings"
	"testing"

	"github.com/malivvan/browser/internal/readability/dom"
)

func TestDOMUtilityWrappers(t *testing.T) {
	doc := parseTestDoc(t, `<!doctype html><html><body>
		<div id="outer" hidden>
			<p class="inner">Hello <a href="/x">link</a> <a href="#anchor">anchor</a></p>
		</div>
		<section style="display: none">Gone</section>
		<section style="visibility: hidden">Invisible</section>
		<section aria-hidden="true">Aria hidden</section>
		<section>Visible</section>
	</body></html>`)

	all := GetElementsByTagName(doc.Body, "*")
	if len(all) == 0 {
		t.Fatal("wildcard query returned nothing")
	}
	both := GetElementsByTagNames(doc.Body, []string{"div", "section"})
	if len(both) != 5 {
		t.Errorf("div+section count = %d, want 5", len(both))
	}

	outer := GetElementsByTagName(doc.Body, "div")[0]
	if IsProbablyVisible(outer) {
		t.Error("hidden div should not be visible")
	}
	sections := GetElementsByTagName(doc.Body, "section")
	for i, hidden := range []bool{true, true, true, false} {
		if got := IsProbablyVisible(sections[i]); got == hidden {
			t.Errorf("section %d visibility = %v, want %v", i, got, !hidden)
		}
	}

	inner := GetElementsByTagName(doc.Body, "p")[0]
	ancestors := GetNodeAncestors(inner, 0)
	if len(ancestors) < 3 || ancestors[0] != outer {
		t.Errorf("ancestors = %v", ancestors)
	}
	if limited := GetNodeAncestors(inner, 1); len(limited) != 1 {
		t.Errorf("limited ancestors = %d, want 1", len(limited))
	}

	created := CreateElement("DIV")
	if created.TagName != "div" {
		t.Errorf("CreateElement lowercases: %q", created.TagName)
	}
	text := CreateTextNode("plain")
	if text.TextContent != "plain" {
		t.Errorf("CreateTextNode = %q", text.TextContent)
	}

	attribute := dom.NewVElement("div")
	attribute.SetAttribute("data-x", "1")
	if got := GetAttribute(attribute, "data-x"); got != "1" {
		t.Errorf("GetAttribute = %q", got)
	}
	if got := GetAttribute(attribute, "missing"); got != "" {
		t.Errorf("missing attribute = %q", got)
	}

	if !HasAncestorTag(inner, "body", 0) {
		t.Error("p should have body ancestor")
	}
	if HasAncestorTag(inner, "body", 1) {
		t.Error("maxDepth 1 should stop before body")
	}
	if HasAncestorTag(inner, "article", 0) {
		t.Error("p has no article ancestor")
	}
	// Unknown node type returns false.
	if HasAncestorTag(nil, "body", 0) {
		t.Error("nil node should have no ancestor")
	}

	if got := GetInnerText(inner, false); !strings.Contains(got, "Hello") {
		t.Errorf("GetInnerText = %q", got)
	}
	if got := GetInnerText(dom.NewVText("  t  "), false); got != "t" {
		t.Errorf("GetInnerText text node = %q", got)
	}
	spaced := dom.NewVElement("p")
	spaced.AppendChild(dom.NewVText("a   b"))
	if got := GetInnerText(spaced, true); got != "a b" {
		t.Errorf("GetInnerText normalize = %q", got)
	}

	// Link density and text density.
	linky := dom.NewVElement("div")
	linky.AppendChild(dom.NewVText("short "))
	link := dom.NewVElement("a")
	link.SetAttribute("href", "/x")
	link.AppendChild(dom.NewVText("a very long link label here"))
	linky.AppendChild(link)
	if density := GetLinkDensity(linky); density <= 0 || density > 1 {
		t.Errorf("GetLinkDensity = %v", density)
	}
	if density := GetLinkDensity(dom.NewVElement("div")); density != 0 {
		t.Errorf("empty GetLinkDensity = %v", density)
	}
	anchorOnly := dom.NewVElement("div")
	a := dom.NewVElement("a")
	a.SetAttribute("href", "#frag")
	a.AppendChild(dom.NewVText("anchor text"))
	anchorOnly.AppendChild(a)
	if density := GetLinkDensity(anchorOnly); density <= 0 || density >= 1 {
		t.Errorf("anchor link density = %v (weighted)", density)
	}
	if density := GetTextDensity(linky); density <= 0 {
		t.Errorf("GetTextDensity = %v", density)
	}
	if density := GetTextDensity(dom.NewVElement("div")); density != 0 {
		t.Errorf("empty GetTextDensity = %v", density)
	}
}

func TestInitializeNodeScores(t *testing.T) {
	div := dom.NewVElement("div")
	InitializeNode(div)
	if div.GetReadabilityData().ContentScore != 5 {
		t.Errorf("div score = %v, want 5", div.GetReadabilityData().ContentScore)
	}
	pre := dom.NewVElement("pre")
	InitializeNode(pre)
	if pre.GetReadabilityData().ContentScore != 3 {
		t.Errorf("pre score = %v, want 3", pre.GetReadabilityData().ContentScore)
	}
	li := dom.NewVElement("li")
	InitializeNode(li)
	if li.GetReadabilityData().ContentScore != -3 {
		t.Errorf("li score = %v, want -3", li.GetReadabilityData().ContentScore)
	}
	h1 := dom.NewVElement("h1")
	InitializeNode(h1)
	if h1.GetReadabilityData().ContentScore != -5 {
		t.Errorf("h1 score = %v, want -5", h1.GetReadabilityData().ContentScore)
	}
}

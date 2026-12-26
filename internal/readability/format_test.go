package readability

import (
	"strings"
	"testing"

	"github.com/malivvan/browser/internal/readability/dom"
)

func TestToHTMLRendersAndSanitizes(t *testing.T) {
	span := dom.NewVElement("span")
	span.AppendChild(dom.NewVText("a < b & c"))
	span.AppendChild(dom.NewVElement("em"))
	if got := ToHTML(span); got != "a &lt; b &amp; c<em></em>" {
		t.Errorf("span ToHTML = %q", got)
	}

	img := dom.NewVElement("img")
	img.SetAttribute("src", "a.png")
	img.SetAttribute("class", "hero")
	if got := ToHTML(img); got != `<img src="a.png"/>` {
		t.Errorf("img ToHTML = %q", got)
	}
	bare := dom.NewVElement("hr")
	if got := ToHTML(bare); got != "<hr/>" {
		t.Errorf("hr ToHTML = %q", got)
	}

	div := dom.NewVElement("div")
	div.SetAttribute("id", "main")
	div.SetAttribute("title", `say "hi"`)
	p := dom.NewVElement("p")
	p.AppendChild(dom.NewVText("Body"))
	div.AppendChild(p)
	got := ToHTML(div)
	if !strings.Contains(got, `<div id="main"`) || !strings.Contains(got, "title=\"say &quot;hi&quot;\"") || !strings.Contains(got, "<p>Body</p>") {
		t.Errorf("div ToHTML = %q", got)
	}
	if strings.Contains(got, "class=") {
		t.Errorf("class attribute should be omitted: %q", got)
	}
	if ToHTML(nil) != "" {
		t.Error("nil ToHTML should be empty")
	}
}

func TestEscapeHTML(t *testing.T) {
	got := escapeHTML("a & b <c> \"d\" 'e'\u00a0f")
	want := "a &amp; b &lt;c&gt; &quot;d&quot; &#039;e&#039;&nbsp;f"
	if got != want {
		t.Errorf("escapeHTML = %q, want %q", got, want)
	}
}

func TestStringifyFormatsBlocks(t *testing.T) {
	doc := parseTestDoc(t, `<!doctype html><html><body>
		<div><p>First paragraph</p><p>Second <span>inline</span> paragraph</p></div>
		<p>With a<br>line break</p>
		<hr>
	</body></html>`)
	text := Stringify(doc.Body)
	if !strings.Contains(text, "First paragraph") || !strings.Contains(text, "Second inline paragraph") {
		t.Errorf("Stringify = %q", text)
	}
	if !strings.Contains(text, "line break") {
		t.Errorf("Stringify missing br: %q", text)
	}
	if strings.Contains(text, "\n\n") {
		t.Errorf("Stringify left consecutive newlines: %q", text)
	}
	if Stringify(nil) != "" {
		t.Error("nil Stringify should be empty")
	}
	br := dom.NewVElement("br")
	if Stringify(br) != "\n" {
		t.Errorf("br Stringify = %q", Stringify(br))
	}
	hr := dom.NewVElement("hr")
	if Stringify(hr) != "\n----------\n" {
		t.Errorf("hr Stringify = %q", Stringify(hr))
	}
}

func TestFormatDocumentExtractTextAndCount(t *testing.T) {
	if got := FormatDocument("\n\nHello\n\n\nWorld\n\n"); got != "Hello\nWorld" {
		t.Errorf("FormatDocument = %q", got)
	}
	div := dom.NewVElement("div")
	div.AppendChild(dom.NewVText("A "))
	span := dom.NewVElement("span")
	span.AppendChild(dom.NewVText("B"))
	div.AppendChild(span)
	if got := ExtractTextContent(div); got != "A B" {
		t.Errorf("ExtractTextContent = %q", got)
	}
	if ExtractTextContent(nil) != "" {
		t.Error("nil ExtractTextContent should be empty")
	}
	if CountNodes(nil) != 0 {
		t.Error("nil CountNodes should be 0")
	}
	// div + text + span + text = 4
	if got := CountNodes(div); got != 4 {
		t.Errorf("CountNodes = %d, want 4", got)
	}
}

func TestSerializeHTMLHelpers(t *testing.T) {
	el := dom.NewVElement("div")
	el.SetAttribute("class", "x")
	el.SetAttribute("id", "y")
	child := dom.NewVElement("input")
	child.SetAttribute("name", "q")
	el.AppendChild(child)
	el.AppendChild(dom.NewVText("a & b"))

	got := SerializeToHTML(el)
	if !strings.Contains(got, `class="x" id="y"`) {
		t.Errorf("attributes should be sorted: %q", got)
	}
	if !strings.Contains(got, `<input name="q"/>`) {
		t.Errorf("self-closing tag missing: %q", got)
	}
	if !strings.Contains(got, "a &amp; b") {
		t.Errorf("text not escaped: %q", got)
	}
	if SerializeToHTML(nil) != "" {
		t.Error("nil node should serialize to empty")
	}
	if got := SerializeToHTML(dom.NewVText("x < y")); got != "x &lt; y" {
		t.Errorf("text serialize = %q", got)
	}

	doc := parseTestDoc(t, `<html><body><p>Hi</p></body></html>`)
	if got := SerializeDocumentToHTML(doc); !strings.HasPrefix(got, "<!DOCTYPE html>\n<html>") {
		t.Errorf("document serialization = %q", got)
	}
	if SerializeDocumentToHTML(nil) != "" {
		t.Error("nil document should serialize to empty")
	}

	var sb strings.Builder
	if err := SerializeToWriter(el, &sb); err != nil {
		t.Fatal(err)
	}
	if sb.String() != SerializeToHTML(el) {
		t.Errorf("writer output mismatch")
	}
	var sb2 strings.Builder
	if err := SerializeDocumentToWriter(doc, &sb2); err != nil {
		t.Fatal(err)
	}
	if sb2.String() != SerializeDocumentToHTML(doc) {
		t.Errorf("document writer output mismatch")
	}
}

func TestPreprocessDocumentRemovesNoise(t *testing.T) {
	doc := parseTestDoc(t, `<!doctype html><html><body>
		<nav>Nav</nav>
		<aside>Aside</aside>
		<script>alert(1)</script>
		<form>Form</form>
		<div class="ad-banner">Ad</div>
		<div id="sponsor-box">Sponsored</div>
		<div role="advertisement">Role ad</div>
		<div data-ad="1">Data ad</div>
		<article><p>Keep this content</p></article>
	</body></html>`)
	body := doc.Body
	PreprocessDocument(doc)
	text := GetInnerText(body, false)
	for _, unwanted := range []string{"Nav", "Aside", "alert(1)", "Form", "Ad", "Sponsored", "Role ad", "Data ad"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("preprocess left %q in %q", unwanted, text)
		}
	}
	if !strings.Contains(text, "Keep this content") {
		t.Errorf("preprocess removed article content: %q", text)
	}

	ad := dom.NewVElement("div")
	ad.SetAttribute("class", "my-advert")
	if !isLikelyAd(ad) {
		t.Error("advert class should be a likely ad")
	}
	slot := dom.NewVElement("div")
	slot.SetAttribute("data-ad-slot", "1")
	if !isLikelyAd(slot) {
		t.Error("data-ad-slot should be a likely ad")
	}
	if isLikelyAd(dom.NewVElement("div")) {
		t.Error("plain div should not be an ad")
	}
}

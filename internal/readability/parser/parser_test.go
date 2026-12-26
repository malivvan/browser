package parser

import (
	"bytes"
	"strings"
	"testing"

	"github.com/malivvan/browser/internal/readability/dom"
)

func TestParseHTMLBuildsDocument(t *testing.T) {
	doc, err := ParseHTML(`<!doctype html><html lang="en"><head><title>T</title></head><body class="page"><p id="one">Hello</p></body></html>`, "https://example.test/")
	if err != nil {
		t.Fatal(err)
	}
	if doc == nil || doc.DocumentElement == nil || doc.Body == nil {
		t.Fatal("incomplete document")
	}
	if doc.BaseURI != "https://example.test/" || doc.DocumentURI != "https://example.test/" {
		t.Errorf("URIs = %q / %q", doc.BaseURI, doc.DocumentURI)
	}
	if doc.DocumentElement.TagName != "html" {
		t.Errorf("document element = %q", doc.DocumentElement.TagName)
	}
	if doc.Body.TagName != "body" || doc.Body.GetAttribute("class") != "page" {
		t.Errorf("body = %+v", doc.Body)
	}
	paras := dom.GetElementsByTagName(doc.Body, "p")
	if len(paras) != 1 || paras[0].GetAttribute("id") != "one" {
		t.Errorf("paragraphs = %v", paras)
	}
	if got := dom.GetInnerText(paras[0], false); got != "Hello" {
		t.Errorf("paragraph text = %q", got)
	}
}

func TestParseHTMLHandlesFragmentsAndEmpty(t *testing.T) {
	// A body without an html node still produces a body.
	doc, err := ParseHTML(`<div>fragment</div>`, "")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Body == nil || doc.DocumentElement == nil {
		t.Fatal("missing body/document element")
	}
	if got := dom.GetInnerText(doc.Body, false); got != "fragment" {
		t.Errorf("fragment text = %q", got)
	}

	doc, err = ParseHTML(``, "")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Body == nil {
		t.Fatal("empty HTML should still have a body")
	}
}

func TestSerializeToHTML(t *testing.T) {
	el := dom.NewVElement("div")
	el.SetAttribute("class", "box")
	el.SetAttribute("id", "main")
	input := dom.NewVElement("input")
	input.SetAttribute("name", "query")
	input.SetAttribute("value", `a & b`)
	el.AppendChild(input)
	el.AppendChild(dom.NewVText("Hello <world>"))
	el.AppendChild(dom.NewVElement("span"))

	got := SerializeToHTML(el)
	want := `<div class="box" id="main"><input name="query" value="a &amp; b"/>Hello &lt;world&gt;<span></span></div>`
	if got != want {
		t.Errorf("SerializeToHTML =\n%q\nwant\n%q", got, want)
	}
	if SerializeToHTML(nil) != "" {
		t.Error("nil node should serialize to empty")
	}
	if got := SerializeToHTML(dom.NewVText("plain")); got != "plain" {
		t.Errorf("text serialization = %q", got)
	}

	doc := dom.NewVDocument(el, el)
	if got := SerializeDocumentToHTML(doc); got != "<!DOCTYPE html>\n"+want {
		t.Errorf("SerializeDocumentToHTML = %q", got)
	}
	if SerializeDocumentToHTML(nil) != "" || SerializeDocumentToHTML(&dom.VDocument{}) != "" {
		t.Error("empty document should serialize to empty")
	}

	var buf bytes.Buffer
	if err := SerializeToWriter(el, &buf); err != nil || buf.String() != want {
		t.Errorf("SerializeToWriter = %q, %v", buf.String(), err)
	}
	buf.Reset()
	if err := SerializeDocumentToWriter(doc, &buf); err != nil || !strings.HasPrefix(buf.String(), "<!DOCTYPE html>") {
		t.Errorf("SerializeDocumentToWriter = %q, %v", buf.String(), err)
	}
}

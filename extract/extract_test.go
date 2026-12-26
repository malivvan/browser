package extract

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

const articleHTML = `<!doctype html><html lang="en">
<head><meta charset="utf-8"><title>Test Page</title></head>
<body>
<header><nav><a href="/">Home</a> <a href="/about">About</a> <a href="/contact">Contact</a></nav></header>
<article>
<h1>Real Article Title</h1>
<p>First paragraph with enough words to be treated as genuine article body
content by the extractor rather than boilerplate navigation that ought to be
dropped during the extraction step entirely.</p>
<p>Second paragraph that also carries enough words to survive extraction as real
content. It links to a <a href="/related">related page</a> using a relative
link that should be resolved to an absolute URL.</p>
<h2>A subheading</h2>
<ul><li>first bullet point with some words</li><li>second bullet point here</li></ul>
</article>
<footer><p>Copyright 2026 boilerplate footer noise that should not be kept.</p></footer>
</body></html>`

func TestMarkdownConversionOfArticle(t *testing.T) {
	res, err := Extract(context.Background(), articleHTML, "https://example.com/post", ModeMarkdown)
	if err != nil {
		t.Fatal(err)
	}
	if !res.HasContent || res.Markdown == "" {
		t.Fatalf("no markdown content: %+v", res)
	}
	for _, want := range []string{"Real Article Title", "First paragraph", "Second paragraph"} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("markdown missing %q:\n%s", want, res.Markdown)
		}
	}
	if res.TokensEst == 0 {
		t.Error("TokensEst not populated")
	}
}

func TestAutoDispatchesArticleVsListing(t *testing.T) {
	article, err := Extract(context.Background(), articleHTML, "https://example.com/post", ModeAuto)
	if err != nil {
		t.Fatal(err)
	}
	if article.Mode != string(ModeArticle) {
		t.Errorf("article mode = %q, want %q", article.Mode, ModeArticle)
	}
	var listing strings.Builder
	listing.WriteString(`<!doctype html><html><head><title>Index</title></head><body><h1>Index</h1><ul>`)
	for i := 0; i < 20; i++ {
		listing.WriteString(`<li><a href="/item/` + strings.Repeat("x", 1) + `">Item ` + string(rune('A'+i%26)) + `</a></li>`)
	}
	listing.WriteString(`</ul></body></html>`)
	got, err := Extract(context.Background(), listing.String(), "https://example.com/", ModeAuto)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != string(ModeStructured) {
		t.Errorf("listing mode = %q, want %q", got.Mode, ModeStructured)
	}
}

func TestStructuredListsHeadingsFormsTables(t *testing.T) {
	src := `<!doctype html><html><head><title>Form Page</title></head><body>
<h1>Heading One</h1><h2>Sub</h2>
<form action="/search" method="post"><input name="q" type="text"><select name="cat"><option>a</option></select><button type="submit">Go</button></form>
<table><caption>Results</caption><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table>
<a href="/one">One</a>
</body></html>`
	res, err := Extract(context.Background(), src, "https://example.com/base", ModeStructured)
	if err != nil {
		t.Fatal(err)
	}
	var data StructuredData
	if err := json.Unmarshal(res.Structured, &data); err != nil {
		t.Fatal(err)
	}
	if data.Title != "Form Page" {
		t.Errorf("title = %q", data.Title)
	}
	if len(data.Headings) != 2 || data.HeadingCounts["h1"] != 1 {
		t.Errorf("headings = %+v counts=%v", data.Headings, data.HeadingCounts)
	}
	if len(data.Forms) != 1 || len(data.Forms[0].Fields) < 2 {
		t.Errorf("forms = %+v", data.Forms)
	}
	if len(data.Tables) != 1 || data.Tables[0].Rows != 2 || data.Tables[0].Cols != 2 {
		t.Errorf("tables = %+v", data.Tables)
	}
	if len(data.Links) != 1 || data.Links[0].Href != "https://example.com/one" {
		t.Errorf("links = %+v", data.Links)
	}
}

func TestExtractIsBounded(t *testing.T) {
	huge := "<html><body><article><h1>Big</h1>" +
		strings.Repeat("<p>"+strings.Repeat("word ", 200)+"</p>", 600) +
		"</article></body></html>"
	res, err := Extract(context.Background(), huge, "https://example.com/big", ModeArticle)
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(res.Text)) > MaxOutputChars+100 {
		t.Errorf("output = %d runes, want bounded at %d", len([]rune(res.Text)), MaxOutputChars)
	}
}

func TestMarkdownFromHTMLAndNode(t *testing.T) {
	md, err := markdownFromHTML(`<h1>Title</h1><p>Hello <strong>world</strong> and <a href="/docs">docs</a></p>`, "https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Title", "Hello", "**world**", "https://example.test/docs"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q:\n%s", want, md)
		}
	}

	md, err = markdownFromHTML(`<ul><li>one</li><li>two</li></ul>`, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md, "- one") || !strings.Contains(md, "- two") {
		t.Errorf("list markdown = %q", md)
	}

	doc, err := html.Parse(strings.NewReader(`<html><body><article><h2>Node title</h2><p>Node body</p></article></body></html>`))
	if err != nil {
		t.Fatal(err)
	}
	article := findFirstElement(doc, "article")
	if article == nil {
		t.Fatal("no article node")
	}
	md, err = markdownFromNode(article, "https://example.test/post")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md, "## Node title") || !strings.Contains(md, "Node body") {
		t.Errorf("node markdown = %q", md)
	}
}

func TestRenderNode(t *testing.T) {
	if renderNode(nil) != "" {
		t.Error("nil node should render empty")
	}
	doc, err := html.Parse(strings.NewReader(`<div id="box"><p>text</p></div>`))
	if err != nil {
		t.Fatal(err)
	}
	box := findFirstElement(doc, "div")
	got := renderNode(box)
	if !strings.Contains(got, `<div id="box">`) || !strings.Contains(got, "<p>text</p>") {
		t.Errorf("renderNode = %q", got)
	}
}

func findFirstElement(node *html.Node, tag string) *html.Node {
	if node == nil {
		return nil
	}
	if node.Type == html.ElementNode && node.Data == tag {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findFirstElement(child, tag); found != nil {
			return found
		}
	}
	return nil
}

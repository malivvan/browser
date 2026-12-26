package extract

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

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

package readability

import (
	"strings"
	"testing"

	"github.com/malivvan/browser/internal/readability/dom"
)

func TestToMarkdownRendersCommonElements(t *testing.T) {
	doc := parseTestDoc(t, `<!doctype html><html><body>
		<h1>Main title</h1>
		<h2>Subtitle</h2>
		<h3>Third level</h3>
		<h4>Fourth</h4>
		<h5>Fifth</h5>
		<h6>Sixth</h6>
		<p>Paragraph with <strong>bold</strong> and <em>em</em> text.</p>
		<pre><code class="language-go">func main() {
    println("hi")
}</code></pre>
		<pre><code class="language-md"># Markdown inside</code></pre>
		<pre>plain preformatted</pre>
		<blockquote>Quoted line one
Quoted line two

Second paragraph</blockquote>
		<ul>
			<li>First item</li>
			<li>Second item<ul><li>Nested one</li><li>Nested two</li></ul></li>
		</ul>
		<ol><li>Ordered one</li><li>Ordered two</li></ol>
		<p>Inline <code>code</code> and <a href="/docs">a link</a> and <a href="/img"><img src="x.png" alt="Logo"></a> and <img src="y.png" alt="Photo" title="A picture"></p>
		<hr>
		<p>Line one<br>Line two</p>
		<table>
			<thead><tr><th>Name</th><th>Value</th></tr></thead>
			<tbody><tr><td>alpha</td><td>1</td></tr><tr><td>beta</td></tr></tbody>
		</table>
		<table><tr><td>No head cell</td></tr></table>
		<script>var ignored = 1;</script>
		<style>.ignored { color: red; }</style>
		<nav>Navigation ignored</nav>
		<aside>Aside ignored</aside>
		<header>Header ignored</header>
		<footer>Footer ignored</footer>
		<form><input type="text"></form>
		<button>Button ignored</button>
		<iframe src="x"></iframe>
		<svg><path/></svg>
		<div>Div content with *stars* and _underscores_ &amp; entities</div>
		<span>Inline span</span>
	</body></html>`)

	md := ToMarkdown(doc.Body)
	for _, want := range []string{
		"# Main title",
		"## Subtitle",
		"### Third level",
		"#### Fourth",
		"##### Fifth",
		"###### Sixth",
		"**bold**",
		"*em*",
		"```go",
		`println("hi")`,
		"````md",
		"plain preformatted",
		"> Quoted line one",
		"- First item",
		"Nested one",
		"1. Ordered one",
		"[a link](/docs)",
		"[Logo](/img)",
		"![Photo](y.png \"A picture\")",
		"---",
		"Line one",
		"| Name | Value |",
		"| --- | --- |",
		"| alpha | 1 |",
		"| beta |  |",
		"Div content with \\*stars\\* and \\_underscores\\_ & entities",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q:\n%s", want, md)
		}
	}
	for _, unwanted := range []string{"ignored = 1", "color: red", "Navigation ignored", "Aside ignored", "Header ignored", "Footer ignored", "Button ignored"} {
		if strings.Contains(md, unwanted) {
			t.Errorf("markdown should omit %q:\n%s", unwanted, md)
		}
	}
	if ToMarkdown(nil) != "" {
		t.Error("nil element should render empty markdown")
	}
}

func TestToMarkdownHandlesCodeAndEmptyBlocks(t *testing.T) {
	// Inline code that itself contains backticks uses a longer delimiter.
	inlineBacktick := dom.NewVElement("p")
	inlineBacktick.AppendChild(dom.NewVElement("code"))
	inlineBacktick.Children[0].(*dom.VElement).AppendChild(dom.NewVText("a `b` c"))
	md := ToMarkdown(inlineBacktick)
	if !strings.Contains(md, "``a `b` c``") {
		t.Errorf("inline code delimiters wrong: %q", md)
	}

	// Code containing only backticks gets padded and wrapped.
	onlyTicks := dom.NewVElement("p")
	onlyTicks.AppendChild(dom.NewVElement("code"))
	onlyTicks.Children[0].(*dom.VElement).AppendChild(dom.NewVText("```"))
	md = ToMarkdown(onlyTicks)
	if !strings.Contains(md, "````") {
		t.Errorf("only-backtick code wrong: %q", md)
	}

	// Empty paragraph, blockquote and list render nothing.
	for _, tag := range []string{"p", "blockquote", "ul", "table", "div"} {
		if got := ToMarkdown(dom.NewVElement(tag)); got != "" {
			t.Errorf("empty <%s> markdown = %q, want empty", tag, got)
		}
	}
}

func TestHelpersEscapeAndJoinMarkdown(t *testing.T) {
	escaped := escapeMarkdown("a *star* _under_ [x] \\ &amp; &lt; &gt; &quot; &#039; &nbsp;")
	for _, want := range []string{`\*star\*`, `\_under\_`, `\[x\]`, `\\`, "&", "<", ">", "\"", "'", " "} {
		if !strings.Contains(escaped, want) {
			t.Errorf("escapeMarkdown missing %q in %q", want, escaped)
		}
	}
	if got := joinMarkdownParts([]string{"Hello", "world", "", ".", "tail"}); got != "Hello world. tail" {
		t.Errorf("joinMarkdownParts = %q", got)
	}
	if got := joinMarkdownParts([]string{"Hello ", "world"}); got != "Hello world" {
		t.Errorf("joinMarkdownParts with trailing space = %q", got)
	}
	if got := joinMarkdownParts([]string{" (paren)", "next"}); got != " (paren) next" {
		t.Errorf("joinMarkdownParts leading punctuation = %q", got)
	}
	if got := getAllTextContent(dom.NewVText("raw")); got != "raw" {
		t.Errorf("getAllTextContent text = %q", got)
	}
	if got := getAllTextContent(dom.NewVElement("img")); got != "" {
		t.Errorf("getAllTextContent empty = %q", got)
	}
}

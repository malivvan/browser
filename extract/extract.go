// Package extract is the assimilation-based extraction dispatcher behind
// browser_extract and snapshot extract blocks: a readability article
// extractor, trafilatura + html-to-markdown conversion, and a structured
// observation (title, headings, forms, tables, links).

package extract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/malivvan/browser/internal/readability"
	"github.com/malivvan/browser/internal/tokenest"
	trafilatura "github.com/tamnd/go-trafilatura"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// Mode selects the extraction shape.
type Mode string

const (
	ModeAuto       Mode = "auto"
	ModeArticle    Mode = "article"
	ModeMarkdown   Mode = "markdown"
	ModeStructured Mode = "structured"
)

// MaxOutputChars bounds one extraction result so a huge page cannot flood the
// model's context or the tool result. Larger results carry a truncation marker.
const MaxOutputChars = 256 * 1024

// Result is one extraction's output.
type Result struct {
	Mode       string `json:"mode"`
	Title      string `json:"title,omitempty"`
	Language   string `json:"language,omitempty"`
	Text       string `json:"text,omitempty"`
	Markdown   string `json:"markdown,omitempty"`
	Structured []byte `json:"-"`
	HasContent bool   `json:"hasContent"`
	TokensEst  int    `json:"tokensEst"`
}

// Heading is one heading line in structured output.
type Heading struct {
	Tag  string `json:"tag"`
	Text string `json:"text"`
}

// FormField is one form control.
type FormField struct {
	Name string `json:"name,omitempty"`
	Type string `json:"type,omitempty"`
}

// FormInfo is one form.
type FormInfo struct {
	Action string      `json:"action,omitempty"`
	Method string      `json:"method,omitempty"`
	Fields []FormField `json:"fields,omitempty"`
}

// TableInfo is one table's dimensions and caption.
type TableInfo struct {
	Rows    int    `json:"rows"`
	Cols    int    `json:"cols"`
	Caption string `json:"caption,omitempty"`
}

// LinkInfo is one link.
type LinkInfo struct {
	Text string `json:"text,omitempty"`
	Href string `json:"href"`
}

// StructuredData is the compact JSON observation of a page.
type StructuredData struct {
	Title         string         `json:"title,omitempty"`
	Language      string         `json:"language,omitempty"`
	Headings      []Heading      `json:"headings,omitempty"`
	HeadingCounts map[string]int `json:"headingCounts,omitempty"`
	Forms         []FormInfo     `json:"forms,omitempty"`
	Tables        []TableInfo    `json:"tables,omitempty"`
	Links         []LinkInfo     `json:"links,omitempty"`
	LinkCount     int            `json:"linkCount,omitempty"`
}

const (
	maxStructuredHeadings = 100
	maxStructuredForms    = 20
	maxStructuredFields   = 40
	maxStructuredTables   = 20
	maxStructuredLinks    = 50
	maxStructuredText     = 160
)

// Extract runs the dispatcher on htmlText in the requested mode. In ModeAuto an
// article-shaped page dispatches to ModeArticle and a link-heavy listing to
// ModeStructured.
func Extract(ctx context.Context, htmlText, baseURL string, mode Mode) (Result, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
	}
	if strings.TrimSpace(htmlText) == "" {
		return Result{Mode: string(mode), HasContent: false}, nil
	}
	switch mode {
	case "", ModeAuto:
		doc, err := parseDocument(htmlText)
		if err != nil {
			return Result{}, err
		}
		if looksLikeListing(doc) {
			return structuredResult(htmlText, baseURL)
		}
		return articleResult(htmlText, baseURL)
	case ModeArticle:
		return articleResult(htmlText, baseURL)
	case ModeMarkdown:
		return markdownResult(htmlText, baseURL)
	case ModeStructured:
		return structuredResult(htmlText, baseURL)
	default:
		return Result{}, fmt.Errorf("unknown extract mode %q (use auto, article, markdown or structured)", mode)
	}
}

func articleResult(htmlText, baseURL string) (Result, error) {
	article, err := readability.Extract(htmlText, baseURL, readability.Options{})
	if err != nil {
		return Result{}, err
	}
	text := boundText(strings.TrimSpace(article.TextContent))
	res := Result{
		Mode:       string(ModeArticle),
		Title:      article.Title,
		Text:       text,
		HasContent: text != "",
		TokensEst:  tokenest.Estimate(text),
	}
	return res, nil
}

func markdownResult(htmlText, baseURL string) (Result, error) {
	doc, err := parseDocument(htmlText)
	if err != nil {
		return Result{}, err
	}
	var (
		md    string
		title string
		lang  string
	)
	if extracted, err := trafilaturaExtract(doc, baseURL); err == nil && extracted != nil && extracted.ContentNode != nil {
		title = strings.TrimSpace(extracted.Metadata.Title)
		lang = strings.TrimSpace(extracted.Metadata.Language)
		if converted, err := markdownFromNode(extracted.ContentNode, baseURL); err == nil {
			md = converted
		}
	}
	// Fallback: our readability port's content, converted to Markdown.
	if strings.TrimSpace(md) == "" {
		article, err := readability.Extract(htmlText, baseURL, readability.Options{})
		if err == nil {
			if title == "" {
				title = article.Title
			}
			if strings.TrimSpace(article.Content) != "" {
				if converted, convErr := markdownFromHTML(article.Content, baseURL); convErr == nil {
					md = converted
				}
			}
			if strings.TrimSpace(md) == "" && article.TextContent != "" {
				md = article.TextContent
			}
		}
	}
	md = boundText(strings.TrimSpace(md))
	if title == "" {
		if docTitle := documentTitle(doc); docTitle != "" {
			title = docTitle
		}
	}
	if lang == "" {
		lang = documentLanguage(doc)
	}
	res := Result{
		Mode:       string(ModeMarkdown),
		Title:      title,
		Language:   lang,
		Markdown:   md,
		Text:       md,
		HasContent: md != "",
		TokensEst:  tokenest.Estimate(md),
	}
	return res, nil
}

func structuredResult(htmlText, baseURL string) (Result, error) {
	data, err := StructuredFromHTML(htmlText, baseURL)
	if err != nil {
		return Result{}, err
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Mode:       string(ModeStructured),
		Title:      data.Title,
		Language:   data.Language,
		Structured: encoded,
		Text:       string(encoded),
		HasContent: len(encoded) > 2,
		TokensEst:  tokenest.Estimate(string(encoded)),
	}, nil
}

// StructuredFromHTML parses htmlText and returns the compact structured
// observation (title, headings, forms, tables, links).
func StructuredFromHTML(htmlText, baseURL string) (StructuredData, error) {
	doc, err := parseDocument(htmlText)
	if err != nil {
		return StructuredData{}, err
	}
	data := StructuredData{
		Title:         documentTitle(doc),
		Language:      documentLanguage(doc),
		HeadingCounts: map[string]int{},
	}
	var base *url.URL
	if parsed, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		base = parsed
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "h1", "h2", "h3", "h4", "h5", "h6":
				data.HeadingCounts[n.Data]++
				if len(data.Headings) < maxStructuredHeadings {
					if text := normalizedText(n); text != "" {
						data.Headings = append(data.Headings, Heading{Tag: n.Data, Text: boundRunes(text, maxStructuredText)})
					}
				}
			case "form":
				if len(data.Forms) < maxStructuredForms {
					form := FormInfo{Action: attr(n, "action"), Method: attr(n, "method")}
					if form.Method == "" {
						form.Method = "get"
					}
					form.Fields = collectFormFields(n)
					data.Forms = append(data.Forms, form)
				}
			case "table":
				if len(data.Tables) < maxStructuredTables {
					data.Tables = append(data.Tables, collectTable(n))
				}
			case "a":
				data.LinkCount++
				if len(data.Links) < maxStructuredLinks {
					href := strings.TrimSpace(attr(n, "href"))
					if href != "" && !strings.HasPrefix(href, "javascript:") && !strings.HasPrefix(href, "mailto:") {
						if base != nil {
							if resolved, err := base.Parse(href); err == nil {
								href = resolved.String()
							}
						}
						text := boundRunes(normalizedText(n), maxStructuredText)
						data.Links = append(data.Links, LinkInfo{Text: text, Href: boundRunes(href, 300)})
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if data.Title == "" && len(data.Headings) > 0 && data.Headings[0].Tag == "h1" {
		data.Title = data.Headings[0].Text
	}
	return data, nil
}

func collectFormFields(form *html.Node) []FormField {
	var fields []FormField
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil || len(fields) >= maxStructuredFields {
			return
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "input", "select", "textarea", "button":
				field := FormField{Name: boundRunes(attr(n, "name"), 80), Type: attr(n, "type")}
				if field.Type == "" {
					field.Type = n.Data
				}
				if field.Name != "" || n.Data == "button" || field.Type == "submit" {
					fields = append(fields, field)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(form)
	return fields
}

func collectTable(table *html.Node) TableInfo {
	info := TableInfo{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "caption":
				if info.Caption == "" {
					info.Caption = boundRunes(normalizedText(n), maxStructuredText)
				}
			case "tr":
				info.Rows++
				cols := 0
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
						span := 1
						if raw := attr(c, "colspan"); raw != "" {
							if parsed, err := strconvAtoi(raw); err == nil && parsed > 0 {
								span = parsed
							}
						}
						cols += span
					}
				}
				if cols > info.Cols {
					info.Cols = cols
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(table)
	return info
}

func strconvAtoi(raw string) (int, error) {
	n := 0
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("empty")
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("not a number")
		}
		n = n*10 + int(r-'0')
		if n > 1000 {
			return 1000, nil
		}
	}
	return n, nil
}

func parseDocument(htmlText string) (*html.Node, error) {
	reader, err := charset.NewReader(strings.NewReader(htmlText), "")
	if err != nil {
		return html.Parse(strings.NewReader(htmlText))
	}
	return html.Parse(reader)
}

func parseURLOrNil(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	return u
}

func documentTitle(doc *html.Node) string {
	var title string
	if n := firstElement(doc, "title"); n != nil {
		title = normalizedText(n)
	}
	if title == "" {
		if n := firstElement(doc, "h1"); n != nil {
			title = normalizedText(n)
		}
	}
	return boundRunes(title, 300)
}

func documentLanguage(doc *html.Node) string {
	var walk func(*html.Node) string
	walk = func(n *html.Node) string {
		if n == nil {
			return ""
		}
		if n.Type == html.ElementNode && n.Data == "html" {
			return strings.TrimSpace(attr(n, "lang"))
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if lang := walk(c); lang != "" {
				return lang
			}
		}
		return ""
	}
	return walk(doc)
}

func firstElement(doc *html.Node, tag string) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil || n == nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == tag {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return found
}

// looksLikeListing reports whether a page is a link-heavy index rather than an
// article, so ModeAuto dispatches to structured extraction.
func looksLikeListing(doc *html.Node) bool {
	links, paragraphs, listItems, headings := 0, 0, 0, 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "a":
				if strings.TrimSpace(attr(n, "href")) != "" {
					links++
				}
			case "p":
				if len(strings.Fields(normalizedText(n))) >= 8 {
					paragraphs++
				}
			case "li":
				listItems++
			case "h1", "h2", "h3":
				headings++
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if links >= 12 && paragraphs <= 2 && (listItems+headings) >= 5 {
		return true
	}
	return links > 25 && paragraphs == 0
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, name) {
			return a.Val
		}
	}
	return ""
}

func normalizedText(n *html.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node == nil {
			return
		}
		if node.Type == html.TextNode {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(node.Data)
			return
		}
		if node.Type == html.ElementNode {
			switch node.Data {
			case "script", "style", "noscript":
				return
			}
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func boundRunes(text string, limit int) string {
	if limit <= 0 {
		return text
	}
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}

func boundText(text string) string {
	if utf8.RuneCountInString(text) <= MaxOutputChars {
		return text
	}
	runes := []rune(text)
	return string(runes[:MaxOutputChars]) + "\n… [extraction truncated]"
}

var mdConverterPool = sync.Pool{
	New: func() any {
		return converter.NewConverter(
			converter.WithPlugins(
				base.NewBasePlugin(),
				commonmark.NewCommonmarkPlugin(),
			),
		)
	},
}

// markdownFromHTML converts an HTML fragment to GitHub-flavoured Markdown.
func markdownFromHTML(rawHTML, pageURL string) (string, error) {
	conv := mdConverterPool.Get().(*converter.Converter)
	defer mdConverterPool.Put(conv)
	var opts []converter.ConvertOptionFunc
	if strings.TrimSpace(pageURL) != "" {
		opts = append(opts, converter.WithDomain(pageURL))
	}
	out, err := conv.ConvertString(rawHTML, opts...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// markdownFromNode converts an extracted *html.Node to Markdown.
func markdownFromNode(node *html.Node, pageURL string) (string, error) {
	conv := mdConverterPool.Get().(*converter.Converter)
	defer mdConverterPool.Put(conv)
	var opts []converter.ConvertOptionFunc
	if strings.TrimSpace(pageURL) != "" {
		opts = append(opts, converter.WithDomain(pageURL))
	}
	out, err := conv.ConvertNode(node, opts...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// renderNode serializes an html.Node back to HTML.
func renderNode(node *html.Node) string {
	if node == nil {
		return ""
	}
	var buf bytes.Buffer
	if err := html.Render(&buf, node); err != nil {
		return ""
	}
	return buf.String()
}

// trafilaturaExtract extracts the primary content with trafilatura (the
// h2m recipe: comments excluded, links and images kept, deduplicated, the
// expensive htmldate scan disabled). It returns nil when nothing was extracted.
func trafilaturaExtract(doc *html.Node, pageURL string) (*trafilatura.ExtractResult, error) {
	var opts trafilatura.Options
	opts.EnableFallback = false
	opts.ExcludeComments = true
	opts.IncludeLinks = true
	opts.IncludeImages = true
	opts.Focus = trafilatura.FavorRecall
	opts.Deduplicate = true
	opts.HtmlDateMode = trafilatura.Disabled
	opts.OwnDocument = true
	if pageURL != "" {
		opts.OriginalURL = parseURLOrNil(pageURL)
	}
	return trafilatura.ExtractDocument(doc, opts)
}

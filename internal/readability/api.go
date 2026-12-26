// Package readability provides functionality to extract readable content from HTML documents.
// It implements an algorithm similar to Mozilla's Readability.js to identify and extract
// the main content from web pages, removing clutter, navigation, ads, and other non-content elements.

package readability

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/malivvan/browser/internal/readability/dom"
	"golang.org/x/net/html"
)

// Options configures one extraction.
type Options struct {
	// CharThreshold is the minimum characters an article must have.
	CharThreshold int
	// NbTopCandidates is the number of top candidates to consider.
	NbTopCandidates int
	// ForcedPageType forces "article" or "listing"/"other" classification.
	ForcedPageType string
	// GenerateAriaTree requests the ARIA tree representation.
	GenerateAriaTree bool
}

// Article is the extracted, metadata-enriched readable content.
type Article struct {
	Title         string
	Byline        string
	Content       string // sanitized HTML of the main content
	TextContent   string // block-separated plain text
	Length        int    // rune count of TextContent
	Excerpt       string
	SiteName      string
	Image         string
	Metadata      map[string]string
	PublishedTime *time.Time
	ModifiedTime  *time.Time
}

// Extract extracts the readable article from htmlContent, resolving relative
// URLs against baseURL and merging OpenGraph / JSON-LD / byline metadata.
func Extract(htmlContent, baseURL string, o Options) (Article, error) {
	rawDoc, err := ParseHTML(htmlContent, baseURL)
	if err != nil {
		return Article{}, err
	}
	meta, md := extractPageMetadata(rawDoc, baseURL)

	opts := ReadabilityOptions{
		CharThreshold:    o.CharThreshold,
		NbTopCandidates:  o.NbTopCandidates,
		GenerateAriaTree: o.GenerateAriaTree,
	}
	switch strings.ToLower(strings.TrimSpace(o.ForcedPageType)) {
	case "", "article":
		opts.ForcedPageType = PageTypeArticle
	case "listing", "other":
		opts.ForcedPageType = PageTypeOther
	default:
		opts.ForcedPageType = PageType(o.ForcedPageType)
	}
	extracted, err := ExtractMozilla(htmlContent, opts)
	if err != nil {
		return Article{}, err
	}

	title := strings.TrimSpace(meta.title)
	if title == "" {
		title = strings.TrimSpace(extracted.Title)
	}
	byline := strings.TrimSpace(meta.byline)
	if byline == "" {
		byline = strings.TrimSpace(extracted.Byline)
	}
	if byline == "" {
		byline = checkByline(htmlContent)
	}

	content := ""
	if extracted.Root != nil {
		content = ToHTML(extracted.Root)
	}
	text := ""
	if content != "" {
		text = strings.TrimSpace(InnerTextHTML(content))
	}
	if text == "" {
		text = strings.TrimSpace(InnerTextHTML(htmlContent))
	}
	excerpt := strings.TrimSpace(meta.excerpt)
	if excerpt == "" {
		excerpt = excerptOf(text, 240)
	}
	image := meta.image
	if image != "" && !strings.HasPrefix(image, "http://") && !strings.HasPrefix(image, "https://") && baseURL != "" {
		if base, err := url.Parse(baseURL); err == nil {
			if resolved, err := base.Parse(image); err == nil {
				image = resolved.String()
			}
		}
	}
	article := Article{
		Title:         title,
		Byline:        byline,
		Content:       content,
		TextContent:   text,
		Length:        len([]rune(text)),
		Excerpt:       excerpt,
		SiteName:      meta.siteName,
		Image:         image,
		Metadata:      md,
		PublishedTime: parseMetaTime(meta.published),
		ModifiedTime:  parseMetaTime(meta.modified),
	}
	return article, nil
}

type pageMeta struct {
	title, byline, excerpt, siteName, image, published, modified string
}

var (
	bylineClassPattern = regexp.MustCompile(`(?i)byline|author|dateline|writtenby|p-author`)
)

func extractPageMetadata(doc *dom.VDocument, baseURL string) (pageMeta, map[string]string) {
	var meta pageMeta
	md := map[string]string{}

	// JSON-LD and moz metadata first.
	jsonld := GetJSONLD(doc)
	if jsonld.Title != "" {
		meta.title = jsonld.Title
	}
	if jsonld.Byline != "" {
		meta.byline = jsonld.Byline
	}
	if jsonld.Excerpt != "" {
		meta.excerpt = jsonld.Excerpt
	}
	if jsonld.SiteName != "" {
		meta.siteName = jsonld.SiteName
	}
	if jsonld.PublishedTime != "" {
		meta.published = jsonld.PublishedTime
	}
	for key, value := range jsonLDMap(doc) {
		if value != "" {
			md[key] = value
		}
	}
	if meta.title == "" {
		if title := strings.TrimSpace(GetArticleTitle(doc)); title != "" {
			meta.title = title
		}
	}

	// OpenGraph / Twitter / standard meta tags. Byline, title, excerpt,
	// site, image, published and modified values are chosen by priority so a
	// twitter handle never outranks an explicit author field.
	metaValues := map[string]string{}
	for _, element := range GetElementsByTagName(doc.DocumentElement, "meta") {
		name := strings.ToLower(strings.TrimSpace(element.GetAttribute("property")))
		if name == "" {
			name = strings.ToLower(strings.TrimSpace(element.GetAttribute("name")))
		}
		if name == "" {
			name = strings.ToLower(strings.TrimSpace(element.GetAttribute("itemprop")))
		}
		content := strings.TrimSpace(element.GetAttribute("content"))
		if name == "" || content == "" {
			continue
		}
		md[name] = content
		// parsely-page carries a JSON metadata blob including author and title.
		if name == "parsely-page" {
			var parsely map[string]any
			if json.Unmarshal([]byte(content), &parsely) == nil {
				if v := stringifyMetaValue(parsely["author"]); v != "" {
					metaValues["parsely-author"] = v
				}
				if v := stringifyMetaValue(parsely["title"]); v != "" {
					if _, ok := metaValues["parsely-title"]; !ok {
						metaValues["parsely-title"] = v
					}
				}
				if v := stringifyMetaValue(parsely["pub_date"]); v != "" {
					metaValues["parsely-pub-date"] = v
				}
			}
			continue
		}
		if _, exists := metaValues[name]; !exists {
			metaValues[name] = content
		}
	}
	pick := func(keys ...string) string {
		for _, key := range keys {
			if v := strings.TrimSpace(metaValues[key]); v != "" {
				return v
			}
		}
		return ""
	}
	if meta.title == "" {
		meta.title = pick("og:title", "twitter:title", "parsely-title", "title")
	}
	if meta.excerpt == "" {
		meta.excerpt = pick("og:description", "twitter:description", "description")
	}
	if meta.siteName == "" {
		meta.siteName = pick("og:site_name", "application-name")
	}
	if meta.image == "" {
		meta.image = pick("og:image", "twitter:image", "twitter:image:src")
	}
	if meta.published == "" {
		meta.published = pick("article:published_time", "og:article:published_time", "datepublished", "parsely-pub-date", "pubdate", "date")
	}
	if meta.modified == "" {
		meta.modified = pick("article:modified_time", "og:updated_time", "datemodified")
	}
	if meta.byline == "" {
		byline := pick("author", "article:author", "og:article:author", "dc:creator", "dcterm:creator", "parsely-author", "byl")
		if byline != "" && !IsURL(byline) {
			meta.byline = byline
		}
	}
	if meta.siteName == "" && baseURL != "" {
		if u, err := url.Parse(baseURL); err == nil {
			meta.siteName = strings.TrimPrefix(u.Hostname(), "www.")
		}
	}
	if meta.published == "" && jsonld.PublishedTime != "" {
		meta.published = jsonld.PublishedTime
	}
	return meta, md
}

func jsonLDMap(doc *dom.VDocument) map[string]string {
	out := map[string]string{}
	for _, el := range GetElementsByTagName(doc.DocumentElement, "script") {
		if !strings.EqualFold(strings.TrimSpace(el.GetAttribute("type")), "application/ld+json") {
			continue
		}
		content := strings.TrimSpace(GetInnerText(el, false))
		content = strings.TrimPrefix(content, "<![CDATA[")
		content = strings.TrimSuffix(content, "]]>")
		var parsed map[string]any
		if json.Unmarshal([]byte(content), &parsed) != nil {
			var list []map[string]any
			if json.Unmarshal([]byte(content), &list) != nil || len(list) == 0 {
				continue
			}
			parsed = list[0]
			for _, item := range list {
				if t, _ := item["@type"].(string); jsonLdArticleTypesRegex.MatchString(t) {
					parsed = item
					break
				}
			}
		}
		if graph, ok := parsed["@graph"].([]any); ok {
			for _, item := range graph {
				if m, ok := item.(map[string]any); ok {
					if t, _ := m["@type"].(string); jsonLdArticleTypesRegex.MatchString(t) {
						parsed = m
						break
					}
				}
			}
		}
		for _, key := range []string{"headline", "name", "description", "datePublished", "dateModified", "articleSection", "inLanguage", "image", "url"} {
			if v, ok := parsed[key]; ok {
				if s := stringifyMetaValue(v); s != "" {
					out[key] = s
				}
			}
		}
		if author := stringifyMetaValue(parsed["author"]); author != "" {
			out["author"] = author
		}
		if publisher := stringifyMetaValue(parsed["publisher"]); publisher != "" {
			out["publisher"] = publisher
		}
		break
	}
	return out
}

func stringifyMetaValue(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case map[string]any:
		if name, ok := t["name"].(string); ok {
			return strings.TrimSpace(name)
		}
		if urlValue, ok := t["url"].(string); ok {
			return strings.TrimSpace(urlValue)
		}
		if content, ok := t["@id"].(string); ok {
			return strings.TrimSpace(content)
		}
	case []any:
		var parts []string
		for _, item := range t {
			if s := stringifyMetaValue(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

// checkByline finds an author/byline element by class, rel or itemprop using
// readeck's byline regex semantics.
func checkByline(rawHTML string) string {
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return ""
	}
	var found string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != "" || n == nil {
			return
		}
		if n.Type == html.ElementNode {
			matches := false
			itempropAuthor := false
			for _, attr := range n.Attr {
				key := strings.ToLower(attr.Key)
				val := strings.ToLower(attr.Val)
				if (key == "class" || key == "rel" || key == "itemprop") && bylineClassPattern.MatchString(val) {
					matches = true
				}
				if key == "itemprop" && strings.Contains(val, "author") {
					itempropAuthor = true
				}
			}
			if matches {
				text := strings.TrimSpace(InnerText(n))
				if itempropAuthor {
					if nested := authorNameText(n); nested != "" {
						text = nested
					}
				}
				text = cleanBylineText(text)
				if text != "" && len(text) < 200 {
					found = text
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	if doc != nil {
		walk(doc)
	}
	return found
}

// authorNameText finds a nested itemprop="name" element inside an author node.
func authorNameText(n *html.Node) string {
	var found string
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if found != "" || node == nil {
			return
		}
		if node.Type == html.ElementNode {
			for _, attr := range node.Attr {
				if strings.EqualFold(attr.Key, "itemprop") && strings.EqualFold(strings.TrimSpace(attr.Val), "name") {
					found = strings.Join(strings.Fields(InnerText(node)), " ")
					return
				}
			}
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return found
}

func cleanBylineText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	text = strings.TrimSpace(text)
	text = strings.TrimRight(text, "—-–|,·•:")
	text = strings.TrimSpace(text)
	if len(text) > 120 {
		text = string([]rune(text)[:120])
	}
	return text
}

func excerptOf(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return strings.TrimSpace(string(runes[:limit])) + "…"
}

func parseMetaTime(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, layout := range []string{
		time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05-0700", "2006-01-02T15:04:05",
		"2006-01-02 15:04:05", "2006-01-02", "02 Jan 2006", "January 2, 2006", "Jan 2, 2006",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return &t
		}
	}
	return nil
}

// classWeightHints mirrors read-readability's grab-article weight table for
// common positive and negative class tokens.
var classWeightHints = map[string]float64{
	"article": 25, "articlebody": 25, "content": 25, "entry-content": 25, "main": 10,
	"post": 10, "story": 10, "text": 10, "hentry": 10,
	"comment": -10, "sidebar": -10, "nav": -25, "navigation": -25, "footer": -25,
	"header": -10, "ad": -25, "ads": -25, "advert": -25, "promo": -25, "sponsor": -25,
	"menu": -25, "share": -10, "social": -10, "related": -10, "widget": -10, "breadcrumb": -25,
}

// classWeightHint returns the summed hint score for a class attribute value.
func classWeightHint(class string) float64 {
	var score float64
	for _, token := range strings.Fields(strings.ToLower(class)) {
		for key, weight := range classWeightHints {
			if token == key || strings.Contains(token, key) {
				score += weight
				break
			}
		}
	}
	return score
}

// PageType represents the type of a page (article, other, etc.)
// This is used to classify pages based on their content structure and characteristics.
type PageType string

const (
	// PageTypeArticle represents a standard article page
	PageTypeArticle PageType = "article"
	// PageTypeOther represents any page that is not a standard article (e.g., index, list, error)
	PageTypeOther PageType = "other"
	// Future types like INDEX, LIST, ERROR can be added here
)

// ReadabilityOptions contains configuration options for the readability extraction process.
// These options control various aspects of the content extraction algorithm, such as
// thresholds, candidate selection, and output format.
type ReadabilityOptions struct {
	// CharThreshold is the minimum number of characters an article must have
	CharThreshold int
	// NbTopCandidates is the number of top candidates to consider
	NbTopCandidates int
	// GenerateAriaTree indicates whether to generate ARIA tree representation
	GenerateAriaTree bool
	// ForcedPageType allows forcing a specific page type classification
	ForcedPageType PageType
	// Parser is a custom HTML parser function (not used in the Go implementation as we use golang.org/x/net/html)
	// This is kept as a placeholder to match the TypeScript API
	// Parser func(string) (*dom.VDocument, error)
}

// DefaultOptions returns a ReadabilityOptions struct with default values.
// This provides a convenient way to get a pre-configured options object
// with reasonable defaults for most extraction scenarios.
//
// Returns:
//   - A ReadabilityOptions struct initialized with default values
func DefaultOptions() ReadabilityOptions {
	return ReadabilityOptions{
		CharThreshold:    500,   // Default minimum character threshold
		NbTopCandidates:  5,     // Default number of top candidates
		GenerateAriaTree: false, // By default, don't generate ARIA tree
	}
}

// ReadabilityArticle represents the result of a readability extraction.
// It contains the extracted content, metadata, and structural information about the page.
type ReadabilityArticle struct {
	Title     string        // Extracted title
	Byline    string        // Extracted byline/author information
	Root      *dom.VElement // Main content root element (if score threshold is met)
	NodeCount int           // Total number of nodes
	PageType  PageType      // Classification of page type

	// Structural elements (set when PageType is ARTICLE but Root is nil)
	Header                *dom.VElement   // Page header element, if identified
	Footer                *dom.VElement   // Page footer element, if identified
	OtherSignificantNodes []*dom.VElement // Other semantically significant nodes

	// Fallback when article extraction fails
	AriaTree *AriaTree // ARIA tree representation
}

// ArticleContent represents the content of an article page.
// This is a simplified view of ReadabilityArticle focused on article-specific content.
type ArticleContent struct {
	Title  string        // Extracted title
	Byline string        // Extracted byline/author
	Root   *dom.VElement // Main content root element
}

// OtherContent represents the content of a non-article page.
// This is used for pages that don't fit the article pattern, such as index pages,
// landing pages, or other non-article content.
type OtherContent struct {
	Title                 string          // Extracted title
	Header                *dom.VElement   // Page header, if identified
	Footer                *dom.VElement   // Page footer, if identified
	OtherSignificantNodes []*dom.VElement // Other semantically significant nodes
	AriaTree              *AriaTree       // ARIA tree representation
}

// GetContentByPageType returns the appropriate content structure based on page type.
// It returns either ArticleContent or OtherContent depending on the page type.
// This allows consumers to handle different page types with type-specific structures.
//
// Returns:
//   - ArticleContent if the page is classified as an article
//   - OtherContent if the page is classified as any other type
func (r *ReadabilityArticle) GetContentByPageType() interface{} {
	if r.PageType == PageTypeArticle {
		return ArticleContent{
			Title:  r.Title,
			Byline: r.Byline,
			Root:   r.Root,
		}
	} else {
		return OtherContent{
			Title:                 r.Title,
			Header:                r.Header,
			Footer:                r.Footer,
			OtherSignificantNodes: r.OtherSignificantNodes,
			AriaTree:              r.AriaTree,
		}
	}
}

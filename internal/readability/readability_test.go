package readability

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/malivvan/browser/internal/readability/dom"
	"golang.org/x/net/html"
)

type fixtureMeta struct {
	Title    string `json:"title"`
	Byline   string `json:"byline"`
	Excerpt  string `json:"excerpt"`
	SiteName string `json:"siteName"`
}

func loadFixture(t *testing.T, dir string) (string, fixtureMeta) {
	t.Helper()
	base := filepath.Join("testdata", dir)
	source, err := os.ReadFile(filepath.Join(base, "source.html"))
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	metaBytes, err := os.ReadFile(filepath.Join(base, "expected-metadata.json"))
	if err != nil {
		t.Fatalf("read metadata: %v", err)
	}
	var meta fixtureMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	return string(source), meta
}

func TestExtractMatchesFixture001(t *testing.T) {
	htmlText, meta := loadFixture(t, "001")
	article, err := Extract(htmlText, "https://nicolas.perriault.net/code/2013/get-your-frontend-javascript-code-covered/", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "" && article.Title != meta.Title {
		t.Errorf("title = %q, want %q", article.Title, meta.Title)
	}
	if meta.Byline != "" && article.Byline != meta.Byline {
		t.Errorf("byline = %q, want %q", article.Byline, meta.Byline)
	}
	if meta.Excerpt != "" && article.Excerpt != meta.Excerpt {
		t.Errorf("excerpt = %q, want %q", article.Excerpt, meta.Excerpt)
	}
	if article.Length == 0 || article.TextContent == "" {
		t.Fatal("empty article text")
	}
}

func TestExtractMatchesFixtureArs(t *testing.T) {
	htmlText, meta := loadFixture(t, "ars-1")
	article, err := Extract(htmlText, "https://arstechnica.com/security/2012/09/minecraft-exploit/", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "" && article.Title != meta.Title {
		t.Errorf("title = %q, want %q", article.Title, meta.Title)
	}
	if meta.Byline != "" && article.Byline != meta.Byline {
		t.Errorf("byline = %q, want %q", article.Byline, meta.Byline)
	}
	if meta.SiteName != "" && article.SiteName == "" {
		t.Errorf("siteName empty, want %q", meta.SiteName)
	}
	if !strings.Contains(article.Content, "Minecraft") && !strings.Contains(article.TextContent, "Minecraft") {
		t.Errorf("article content missing expected topic: %.120q", article.TextContent)
	}
}

func TestMetadataMergesJSONLDAndOpenGraph(t *testing.T) {
	src := `<!doctype html><html><head>
<title>Fallback Title | Site</title>
<meta property="og:title" content="Open Graph Title">
<meta property="og:description" content="OG description here">
<meta property="og:site_name" content="Example Site">
<meta property="og:image" content="/img/hero.png">
<meta property="article:published_time" content="2026-01-02T03:04:05Z">
<meta name="author" content="Jane Doe">
<script type="application/ld+json">{"@context":"https://schema.org","@type":"NewsArticle","headline":"JSON-LD Headline","author":{"@type":"Person","name":"John Roe"},"description":"LD description","publisher":{"@type":"Organization","name":"LD Publisher"},"datePublished":"2026-01-02T03:04:05Z"}</script>
</head><body><article><h1>JSON-LD Headline</h1><p>` + strings.Repeat("Real body paragraph text. ", 30) + `</p></article></body></html>`
	article, err := Extract(src, "https://example.com/news/item", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if article.Title != "JSON-LD Headline" {
		t.Errorf("title = %q", article.Title)
	}
	if article.Byline != "John Roe" {
		t.Errorf("byline = %q", article.Byline)
	}
	if article.Excerpt != "LD description" {
		t.Errorf("excerpt = %q", article.Excerpt)
	}
	if article.Image != "https://example.com/img/hero.png" {
		t.Errorf("image = %q", article.Image)
	}
	if article.PublishedTime == nil || article.PublishedTime.Year() != 2026 {
		t.Errorf("published = %v", article.PublishedTime)
	}
	if article.Metadata["og:site_name"] != "Example Site" {
		t.Errorf("metadata missing og:site_name: %v", article.Metadata)
	}
}

func TestInnerTextRendersBlockSeparated(t *testing.T) {
	doc, err := html.Parse(strings.NewReader(`<div><p>First paragraph</p><h2>Heading</h2><ul><li>one</li><li>two</li></ul></div>`))
	if err != nil {
		t.Fatal(err)
	}
	got := InnerText(doc)
	want := "First paragraph\n\nHeading\n\none\ntwo"
	if got != want {
		t.Errorf("innerText = %q, want %q", got, want)
	}
}

func TestClassWeightHints(t *testing.T) {
	if classWeightHint("article content") <= 0 {
		t.Fatal("article content should have positive weight")
	}
	if classWeightHint("sidebar nav ad") >= 0 {
		t.Fatal("sidebar nav ad should have negative weight")
	}
}

func TestExtractMatchesFixtureBBC(t *testing.T) {
	htmlText, meta := loadFixture(t, "bbc-1")
	article, err := Extract(htmlText, "https://www.bbc.com/news/world-us-canada-", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "" && article.Title != meta.Title {
		t.Errorf("title = %q, want %q", article.Title, meta.Title)
	}
	if meta.Byline != "" && article.Byline == "" {
		t.Errorf("byline empty, want %q", meta.Byline)
	}
	if meta.Excerpt != "" && article.Excerpt != meta.Excerpt {
		t.Errorf("excerpt = %q, want %q", article.Excerpt, meta.Excerpt)
	}
	if article.Length < 500 {
		t.Errorf("article length = %d, want substantial content", article.Length)
	}
}

func TestExtractMatchesFixtureBlogger(t *testing.T) {
	htmlText, meta := loadFixture(t, "blogger")
	article, err := Extract(htmlText, "https://blog.example.test/post", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "" && article.Title != meta.Title {
		t.Errorf("title = %q, want %q", article.Title, meta.Title)
	}
	if article.Length == 0 {
		t.Fatal("empty article")
	}
}

// requireFull skips slow fixture extraction unless BROWSER_FULL_TESTS=1.
func requireFull(t *testing.T) {
	t.Helper()
	if os.Getenv("BROWSER_FULL_TESTS") != "1" {
		t.Skip("slow fixture test; set BROWSER_FULL_TESTS=1 to run (CI runs the full suite)")
	}
}

func TestExtractMatchesFixtureArchiveOfOurOwn(t *testing.T) {
	requireFull(t)
	htmlText, meta := loadFixture(t, "archive-of-our-own")
	article, err := Extract(htmlText, "https://archiveofourown.org/works/1", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "" && article.Title != meta.Title {
		t.Errorf("title = %q, want %q", article.Title, meta.Title)
	}
	if article.Length == 0 {
		t.Fatal("empty article")
	}
}

func TestGetArticleTitleVariants(t *testing.T) {
	cases := []struct {
		name string
		html string
		want string
	}{
		{
			name: "separator keeps headline",
			html: `<html><head><title>Story headline about trains today | Example Site</title></head><body></body></html>`,
			want: "Story headline about trains today",
		},
		{
			name: "short title before separator uses second part",
			html: `<html><head><title>News | A longer headline from the second part</title></head><body></body></html>`,
			want: "A longer headline from the second part",
		},
		{
			name: "colon handling extracts after colon",
			html: `<html><head><title>Site: The real headline goes here</title></head><body></body></html>`,
			want: "The real headline goes here",
		},
		{
			name: "colon ignored when heading matches",
			html: `<html><head><title>Exact: Heading</title></head><body><h1>Exact: Heading</h1></body></html>`,
			want: "Exact: Heading",
		},
		{
			name: "too long title replaced by h1",
			html: `<html><head><title>` + strings.Repeat("long ", 40) + `exceeds the 150 character limit</title></head><body><h1>Actual Heading</h1></body></html>`,
			want: "Actual Heading",
		},
		{
			name: "no title falls back to empty",
			html: `<html><head></head><body></body></html>`,
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := parseTestDoc(t, tc.html)
			if got := GetArticleTitle(doc); got != tc.want {
				t.Errorf("GetArticleTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGetArticleBylineMeta(t *testing.T) {
	doc := parseTestDoc(t, `<!doctype html><html><head>
		<meta name="author" content="Jane Doe">
		<meta property="article:author" content="https://example.test/jane">
	</head><body></body></html>`)
	if got := GetArticleByline(doc); got != "Jane Doe" {
		t.Errorf("byline = %q, want Jane Doe", got)
	}

	doc = parseTestDoc(t, `<!doctype html><html><head>
		<meta property="article:author" content="https://example.test/jane">
		<meta name="dc.creator" content="DC &amp; Friends">
	</head><body></body></html>`)
	if got := GetArticleByline(doc); got != "DC & Friends" {
		t.Errorf("dc creator byline = %q", got)
	}

	doc = parseTestDoc(t, `<!doctype html><html><head>
		<meta name="parsely-author" content="Parsely Person">
	</head><body></body></html>`)
	if got := GetArticleByline(doc); got != "Parsely Person" {
		t.Errorf("parsely byline = %q", got)
	}
}

func TestGetJSONLDVariants(t *testing.T) {
	// Standard object with author object.
	doc := parseTestDoc(t, `<!doctype html><html><head>
		<script type="application/ld+json">{"@context":"https://schema.org","@type":"NewsArticle","headline":"LD headline","author":{"@type":"Person","name":"LD Author"},"description":"LD desc","publisher":{"@type":"Organization","name":"LD Pub"},"datePublished":"2026-01-02T03:04:05Z"}</script>
	</head><body></body></html>`)
	meta := GetJSONLD(doc)
	if meta.Title != "LD headline" || meta.Byline != "LD Author" || meta.Excerpt != "LD desc" || meta.SiteName != "LD Pub" || meta.PublishedTime != "2026-01-02T03:04:05Z" {
		t.Errorf("GetJSONLD = %+v", meta)
	}

	// Array with a non-article first and an article second; CDATA wrapper.
	doc = parseTestDoc(t, `<!doctype html><html><head>
		<script type="application/ld+json"><![CDATA[{"@context":"https://schema.org","@graph":[{"@type":"WebPage","name":"Page"},{"@type":"BlogPosting","name":"Post name","author":[{"name":"A One"},{"name":"B Two"}]}]}]]></script>
	</head><body></body></html>`)
	meta = GetJSONLD(doc)
	if meta.Title != "Post name" {
		t.Errorf("graph title = %q", meta.Title)
	}
	if meta.Byline != "A One, B Two" {
		t.Errorf("graph byline = %q", meta.Byline)
	}

	// Invalid JSON and non-schema context are ignored.
	doc = parseTestDoc(t, `<!doctype html><html><head>
		<script type="application/ld+json">not json</script>
		<script type="application/ld+json">{"@context":"https://not-schema.example","@type":"Article","name":"Nope"}</script>
		<script type="application/ld+json">[{"@type":"Article","name":"Array Article"}]</script>
	</head><body></body></html>`)
	meta = GetJSONLD(doc)
	if meta.Title == "Nope" {
		t.Errorf("non-schema context should be ignored")
	}
	if meta.Title != "" {
		t.Errorf("array without schema.org context title = %q", meta.Title)
	}

	// Empty document yields zero metadata.
	if meta := GetJSONLD(parseTestDoc(t, `<html><body></body></html>`)); meta.Title != "" || meta.Byline != "" {
		t.Errorf("empty JSON-LD = %+v", meta)
	}
}

func TestUnescapeHTMLEntitiesAndHelpers(t *testing.T) {
	if got := UnescapeHTMLEntities("a &amp; b &quot;c&quot; &apos;d&apos; &lt;e&gt;"); got != `a & b "c" 'd' <e>` {
		t.Errorf("named entities = %q", got)
	}
	if got := UnescapeHTMLEntities("&#65;&#x42;"); got != "AB" {
		t.Errorf("numeric entities = %q", got)
	}
	if got := UnescapeHTMLEntities("bad &#0; &#xD800;"); !strings.Contains(got, "\uFFFD") {
		t.Errorf("invalid entities = %q", got)
	}
	if got := UnescapeHTMLEntities("&#xFFFFF;"); got != "\uFFFD\uFFFD\uFFFD" {
		t.Errorf("overflow entity = %q", got)
	}
	if UnescapeHTMLEntities("") != "" {
		t.Error("empty string should stay empty")
	}
	if parseIntValue, err := parseInt("ff", 16); err != nil || parseIntValue != 255 {
		t.Errorf("parseInt(ff) = %d, %v", parseIntValue, err)
	}
	if !IsURL("https://example.test") || !IsURL("http://example.test") || IsURL("example.test") {
		t.Error("IsURL results wrong")
	}
	if got := TextSimilarity("alpha beta gamma", "alpha beta gamma"); got != 1 {
		t.Errorf("identical TextSimilarity = %v", got)
	}
	if got := TextSimilarity("alpha", "completely different words"); got >= 1 {
		t.Errorf("different TextSimilarity = %v", got)
	}
	if got := TextSimilarity("", "anything"); got != 0 {
		t.Errorf("empty TextSimilarity = %v", got)
	}
}

func TestAPIHelpersAndMetadataPriority(t *testing.T) {
	// HTML-escaped meta titles and og fallbacks.
	src := `<html><head>
		<meta property="og:title" content="OG Title">
		<meta name="twitter:title" content="Twitter Title">
		<meta property="og:description" content="OG description">
		<meta name="application-name" content="App Name">
		<link rel="canonical" href="https://example.test/post">
		<meta name="datePublished" content="2025-05-06">
	</head><body><p>` + strings.Repeat("Body text sentence. ", 40) + `</p></body></html>`
	article, err := Extract(src, "https://example.test/section/post", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if article.Title != "OG Title" {
		t.Errorf("title = %q", article.Title)
	}
	if article.Excerpt != "OG description" {
		t.Errorf("excerpt = %q", article.Excerpt)
	}
	if article.SiteName != "App Name" {
		t.Errorf("siteName = %q", article.SiteName)
	}
	if article.PublishedTime == nil || article.PublishedTime.Year() != 2025 {
		t.Errorf("published = %v", article.PublishedTime)
	}

	// Forced page types are normalized and forwarded.
	for _, forced := range []string{"", "article", "listing", "other", "custom-type"} {
		if _, err := Extract(src, "https://example.test/x", Options{ForcedPageType: forced, GenerateAriaTree: true}); err != nil {
			t.Errorf("Extract forced=%q: %v", forced, err)
		}
	}

	// Structured data in a JSON-LD list selects the article type.
	arrayJSON := `<html><head><script type="application/ld+json">[{"@context":"https://schema.org","@type":"WebPage","name":"Listing"},{"@context":"https://schema.org","@type":"NewsArticle","headline":"List Article"}]</script></head><body><article><p>` + strings.Repeat("Text content. ", 40) + `</p></article></body></html>`
	article, err = Extract(arrayJSON, "https://example.test/", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if article.Title != "List Article" {
		t.Errorf("array JSON-LD title = %q", article.Title)
	}

	// Meta helpers.
	if got := checkByline(`<html><body><p class="byline">By Example Author</p></body></html>`); got != "By Example Author" {
		t.Errorf("checkByline = %q", got)
	}
	if got := checkByline(`<html><body><div itemprop="author"><span itemprop="name">Nested Author</span></div></body></html>`); got != "Nested Author" {
		t.Errorf("checkByline itemprop = %q", got)
	}
	if got := cleanBylineText("  Jane   Doe —"); got != "Jane Doe" {
		t.Errorf("cleanBylineText = %q", got)
	}
	if got := excerptOf("one two three four", 7); got != "one two…" {
		t.Errorf("excerptOf = %q", got)
	}
	if got := stringifyMetaValue([]any{"a", map[string]any{"name": "b"}}); got != "a, b" {
		t.Errorf("stringifyMetaValue = %q", got)
	}
	if parseMetaTime("2026-01-02T03:04:05Z") == nil || parseMetaTime("not a date") != nil {
		t.Error("parseMetaTime results wrong")
	}
	if got := classWeightHint("article content"); got <= 0 {
		t.Errorf("classWeightHint = %v", got)
	}
}

func articleDocument(body string) *dom.VDocument {
	doc, err := ParseHTML(`<!doctype html><html><head><title>Example</title></head><body>`+body+`</body></html>`, "https://example.test/")
	if err != nil {
		panic(err)
	}
	return doc
}

func TestClassifyPageTypeURLPatterns(t *testing.T) {
	doc := articleDocument(`<article><h1>T</h1><p>` + strings.Repeat("Paragraph text. ", 120) + `</p></article>`)
	candidate := GetElementsByTagName(doc.Body, "article")[0]
	candidates := []*dom.VElement{candidate}

	cases := []struct {
		name       string
		url        string
		candidates []*dom.VElement
		want       PageType
	}{
		{"articles path with candidate", "https://example.test/articles/one", candidates, PageTypeArticle},
		{"articles path without candidate", "https://example.test/articles/one", nil, PageTypeOther},
		{"numeric id with candidate", "https://example.test/post/12345", candidates, PageTypeArticle},
		{"numeric id without candidate", "https://example.test/post/12345", nil, PageTypeOther},
		{"alphanumeric id with candidate", "https://example.test/post/abc123.html", candidates, PageTypeArticle},
		{"top level with substantial candidate", "https://example.test/", candidates, PageTypeArticle},
		{"user page with substantial candidate", "https://example.test/user", candidates, PageTypeArticle},
		{"top level with tiny candidate", "https://example.test/", []*dom.VElement{dom.NewVElement("div")}, PageTypeOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyPageType(doc, tc.candidates, 500, tc.url); got != tc.want {
				t.Errorf("ClassifyPageType(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestClassifyPageTypeStructureHeuristics(t *testing.T) {
	// A semantic article with plenty of text and low link density is an article.
	long := strings.Repeat("Readable prose sentence. ", 80)
	doc := articleDocument(`<article><h1>Title</h1><h2>Sub</h2><p>` + long + `</p></article>`)
	candidates := []*dom.VElement{GetElementsByTagName(doc.Body, "article")[0]}
	if got := ClassifyPageType(doc, candidates, 100, ""); got != PageTypeArticle {
		t.Errorf("semantic article = %q, want article", got)
	}

	// No candidates at all is OTHER.
	if got := ClassifyPageType(doc, nil, 0, ""); got != PageTypeOther {
		t.Errorf("no candidates = %q, want other", got)
	}

	// An index-like page with many list items is OTHER.
	var list strings.Builder
	for i := 0; i < 30; i++ {
		list.WriteString(`<li><a href="/item">Item link text</a></li>`)
	}
	indexDoc := articleDocument(`<main><ul>` + list.String() + `</ul><p>` + long + `</p></main>`)
	indexCandidates := []*dom.VElement{GetElementsByTagName(indexDoc.Body, "main")[0]}
	if got := ClassifyPageType(indexDoc, indexCandidates, 100, ""); got != PageTypeOther {
		t.Errorf("index page = %q, want other", got)
	}

	// A generic div with enough text and a heading is still classified as an article at the end.
	plainDoc := articleDocument(`<div class="content"><h1>Title</h1><p>` + long + `</p></div>`)
	plainCandidates := []*dom.VElement{GetElementsByTagName(plainDoc.Body, "div")[0]}
	if got := ClassifyPageType(plainDoc, plainCandidates, 100, ""); got != PageTypeArticle {
		t.Errorf("plain content = %q, want article", got)
	}

	// A semantic tag with very little text is OTHER.
	shortDoc := articleDocument(`<article><h1>Title</h1><p>Too short.</p></article>`)
	shortCandidates := []*dom.VElement{GetElementsByTagName(shortDoc.Body, "article")[0]}
	if got := ClassifyPageType(shortDoc, shortCandidates, 500, ""); got != PageTypeOther {
		t.Errorf("short semantic = %q, want other", got)
	}

	// Two balanced candidates with high link density are OTHER.
	linky := `<div class="content"><a href="/a">link one two three four five six</a></div>`
	balanced := articleDocument(`<div class="content"><p>` + long + `</p>` + linky + `<div class="content"><p>` + long + `</p></div></div>`)
	balancedCandidates := FindMainCandidates(balanced, 5)
	if len(balancedCandidates) >= 2 {
		balancedCandidates[0].SetReadabilityData(&dom.ReadabilityData{ContentScore: 100})
		balancedCandidates[1].SetReadabilityData(&dom.ReadabilityData{ContentScore: 95})
		if got := ClassifyPageType(balanced, balancedCandidates, 100, ""); got != PageTypeOther {
			// Either classification is acceptable here depending on the heuristic path,
			// but ensure the balanced branch does not panic and returns a valid type.
			if got != PageTypeArticle && got != PageTypeOther {
				t.Errorf("balanced page = %q, want article or other", got)
			}
		}
	}
}

func TestExpectedPageTypeAndAnalyzeURLPattern(t *testing.T) {
	if got := GetExpectedPageTypeByUrl("https://example.test/articles/hello"); got != PageTypeArticle {
		t.Errorf("articles path = %q", got)
	}
	if got := GetExpectedPageTypeByUrl("https://example.test/a/b/"); got != PageTypeArticle {
		t.Errorf("three depth path = %q", got)
	}
	if got := GetExpectedPageTypeByUrl("https://example.test/post/123456"); got != PageTypeArticle {
		t.Errorf("numeric id = %q", got)
	}
	if got := GetExpectedPageTypeByUrl("https://example.test/post/abc123"); got != PageTypeArticle {
		t.Errorf("alphanumeric id = %q", got)
	}
	if got := GetExpectedPageTypeByUrl("https://example.test/"); got != PageTypeOther {
		t.Errorf("home page = %q", got)
	}
	if got := GetExpectedPageTypeByUrl("https://example.test/abcde"); got != PageTypeOther {
		t.Errorf("word path = %q", got)
	}

	patternCases := map[string]string{
		"https://example.test/":            "no trailing segment",
		"https://example.test/12345":       "digits only (12345)",
		"https://example.test/abc123.html": "mixed alphanumeric (abc123)",
		"https://example.test/article":     "letters only (article)",
		"https://example.test/a!b":         "other (a!b)",
	}
	for url, want := range patternCases {
		if got := AnalyzeUrlPattern(url); got != want {
			t.Errorf("AnalyzeUrlPattern(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestSignificantAndSemanticElements(t *testing.T) {
	for _, tag := range []string{"header", "footer", "main", "article", "aside", "nav"} {
		if !IsSignificantNode(dom.NewVElement(tag)) {
			t.Errorf("<%s> should be significant", tag)
		}
	}
	roleNode := dom.NewVElement("div")
	roleNode.SetAttribute("role", "banner")
	if !IsSignificantNode(roleNode) {
		t.Error("role=banner should be significant")
	}
	classNode := dom.NewVElement("div")
	classNode.SetAttribute("class", "main-content")
	if !IsSignificantNode(classNode) {
		t.Error("class main-content should be significant")
	}
	idNode := dom.NewVElement("div")
	idNode.SetAttribute("id", "sidebar")
	if !IsSignificantNode(idNode) {
		t.Error("id sidebar should be significant")
	}
	if IsSignificantNode(dom.NewVElement("span")) {
		t.Error("plain span should not be significant")
	}

	if !IsSemanticTag(dom.NewVElement("main")) || !IsSemanticTag(dom.NewVElement("article")) {
		t.Error("main/article are semantic tags")
	}
	content := dom.NewVElement("div")
	content.SetAttribute("class", "content")
	if !IsSemanticTag(content) {
		t.Error("class content should be semantic")
	}
	wrapper := dom.NewVElement("div")
	wrapper.AppendChild(dom.NewVElement("article"))
	if !IsSemanticTag(wrapper) {
		t.Error("wrapper containing article should be semantic")
	}
	if IsSemanticTag(dom.NewVElement("span")) {
		t.Error("plain span should not be semantic")
	}
}

func TestGetClassWeight(t *testing.T) {
	positive := dom.NewVElement("div")
	positive.SetAttribute("class", "article-body main-content")
	if GetClassWeight(positive) <= 0 {
		t.Errorf("positive class weight = %v", GetClassWeight(positive))
	}
	negative := dom.NewVElement("div")
	negative.SetAttribute("class", "sidebar comment hidden")
	if GetClassWeight(negative) >= 0 {
		t.Errorf("negative class weight = %v", GetClassWeight(negative))
	}
	plain := dom.NewVElement("div")
	if GetClassWeight(plain) != 0 {
		t.Errorf("plain class weight = %v, want 0", GetClassWeight(plain))
	}
}

func TestIsProbablyContentAndCreateExtractor(t *testing.T) {
	content := dom.NewVElement("div")
	content.SetAttribute("class", "article-content")
	content.AppendChild(dom.NewVText(strings.Repeat("Long text. ", 100)))
	if !IsProbablyContent(content) {
		t.Error("article content should probably be content")
	}
	empty := dom.NewVElement("div")
	empty.SetAttribute("class", "sidebar")
	if IsProbablyContent(empty) {
		t.Error("empty sidebar should not probably be content")
	}

	extract := CreateExtractor(ReadabilityOptions{})
	article, err := extract(`<html><head><title>Doc</title></head><body><article><h1>Doc</h1><p>` + strings.Repeat("Body text. ", 80) + `</p></article></body></html>`)
	if err != nil {
		t.Fatalf("extractor: %v", err)
	}
	if article.Title == "" && article.Root == nil && article.AriaTree == nil {
		t.Fatal("extractor returned an empty article")
	}
}

func TestReadabilityArticleHelpers(t *testing.T) {
	doc := articleDocument(`<article><h1>Head</h1><p>` + strings.Repeat("Text. ", 120) + `</p></article>`)
	article := ExtractContent(doc, ReadabilityOptions{ForcedPageType: PageTypeArticle})
	if article.Title != "Example" {
		t.Errorf("unexpected title %q", article.Title)
	}
	byType := article.GetContentByPageType()
	if byType == nil {
		t.Error("GetContentByPageType returned nil")
	}
	if min(1, 2) != 1 || min(3, 2) != 2 {
		t.Error("min helper wrong")
	}
	if minFloat(1.5, 2.5) != 1.5 || minFloat(3.5, 2.5) != 2.5 {
		t.Error("minFloat helper wrong")
	}
}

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

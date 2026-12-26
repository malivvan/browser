package readability

import (
	"strings"
	"testing"
)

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

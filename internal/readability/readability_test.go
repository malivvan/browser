package readability

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// requireFull skips slow fixture extraction unless EIDOS_FULL_TESTS=1.
func requireFull(t *testing.T) {
	t.Helper()
	if os.Getenv("EIDOS_FULL_TESTS") != "1" {
		t.Skip("slow fixture test; set EIDOS_FULL_TESTS=1 to run (CI runs the full suite)")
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

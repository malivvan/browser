package extract

import (
	"bytes"
	"strings"
	"sync"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	trafilatura "github.com/tamnd/go-trafilatura"
	"golang.org/x/net/html"
)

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

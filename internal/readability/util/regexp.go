package util

import "regexp"

// DefaultNTopCandidates is the number of top candidates considered when analyzing candidates.
const DefaultNTopCandidates = 5

// DefaultCharThreshold is the minimum number of characters an article must have to be returned.
const DefaultCharThreshold = 500

// DefaultTagsToScore is the default set of element tags that are scored.
var DefaultTagsToScore = []string{
	"section", "h2", "h3", "h4", "h5", "h6", "p", "td", "pre",
}

// Regexps holds all regular expressions used by readability.
var Regexps = struct {
	// UnlikelyCandidates matches elements that are unlikely to be content.
	UnlikelyCandidates *regexp.Regexp

	// OkMaybeItsACandidate matches elements that may still be a candidate even if they matched UnlikelyCandidates.
	OkMaybeItsACandidate *regexp.Regexp

	// Positive matches elements that are likely to be content.
	Positive *regexp.Regexp

	// Negative matches elements that are unlikely to be content.
	Negative *regexp.Regexp

	// Commas matches comma characters across Latin, Sindhi, Chinese and other scripts.
	Commas *regexp.Regexp

	// Normalize matches runs of whitespace for normalization.
	Normalize *regexp.Regexp
}{
	UnlikelyCandidates:   regexp.MustCompile(`-ad-|ai2html|banner|breadcrumbs|combx|comment|community|cover-wrap|disqus|extra|footer|gdpr|header|legends|menu|related|remark|replies|rss|shoutbox|sidebar|skyscraper|social|sponsor|supplemental|ad-break|agegate|pagination|pager|popup|yom-remote`),
	OkMaybeItsACandidate: regexp.MustCompile(`and|article|body|column|content|main|shadow`),
	Positive:             regexp.MustCompile(`article|body|content|entry|hentry|h-entry|main|page|pagination|post|text|blog|story`),
	Negative:             regexp.MustCompile(`-ad-|hidden|^hid$| hid$| hid |^hid |banner|combx|comment|com-|contact|footer|gdpr|masthead|media|meta|outbrain|promo|related|scroll|share|shoutbox|sidebar|skyscraper|sponsor|shopping|tags|widget`),
	Commas:               regexp.MustCompile(`,|،|﹐|︐|︑|⹁|⹔|⹒|，|、`),
	Normalize:            regexp.MustCompile(`\s{2,}`),
}

// DivToPElems is the set of elements treated as block-level by hasChildBlockElement.
var DivToPElems = map[string]bool{
	"blockquote": true,
	"dl":         true,
	"div":        true,
	"img":        true,
	"ol":         true,
	"p":          true,
	"pre":        true,
	"table":      true,
	"ul":         true,
}

// PhrasingElems is the list of elements treated as phrasing content by isPhrasingContent.
var PhrasingElems = []string{
	"abbr", "audio", "b", "bdo", "br", "button", "cite", "code", "data",
	"datalist", "dfn", "em", "embed", "i", "img", "input", "kbd", "label",
	"mark", "math", "meter", "noscript", "object", "output", "progress", "q",
	"ruby", "samp", "script", "select", "small", "span", "strong", "sub",
	"sup", "textarea", "time", "var", "wbr",
}

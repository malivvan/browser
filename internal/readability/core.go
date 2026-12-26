// Package readability provides functionality to extract readable content from HTML documents.
// It implements an algorithm similar to Mozilla's Readability.js to identify and extract
// the main content from web pages, removing clutter, navigation, ads, and other non-content elements.

package readability

import (
	"regexp"
	"strings"

	"github.com/malivvan/browser/internal/readability/dom"
	"github.com/malivvan/browser/internal/readability/util"
)

// Extract extracts the article content from HTML.
// This is the main entry point for the readability extraction process.
// It parses the HTML, preprocesses the document, and extracts the main content
// based on the provided options.
//
// Parameters:
//   - html: The HTML string to extract content from
//   - options: Configuration options for the extraction process
//
// Returns:
//   - A ReadabilityArticle containing the extracted content and metadata
//   - An error if the HTML parsing fails
func ExtractMozilla(html string, options ReadabilityOptions) (ReadabilityArticle, error) {
	// Parse HTML to create virtual DOM
	doc, err := ParseHTML(html, "")
	if err != nil {
		return ReadabilityArticle{}, err
	}

	// Execute preprocessing
	PreprocessDocument(doc)

	// Set default values if not provided
	if options.CharThreshold <= 0 {
		options.CharThreshold = util.DefaultCharThreshold
	}

	if options.NbTopCandidates <= 0 {
		options.NbTopCandidates = util.DefaultNTopCandidates
	}

	// Set default page type if not specified
	if options.ForcedPageType == "" {
		options.ForcedPageType = PageTypeArticle
	}

	// Extract content
	return ExtractContent(doc, options), nil
}

// ExtractContent extracts the main content from a document.
// This is the core function for content extraction that implements the main
// readability algorithm to identify and extract the primary content.
//
// Parameters:
//   - doc: The parsed HTML document as a VDocument
//   - options: Configuration options for the extraction process
//
// Returns:
//   - A ReadabilityArticle containing the extracted content and metadata
func ExtractContent(doc *dom.VDocument, options ReadabilityOptions) ReadabilityArticle {
	// Set default values if not provided
	charThreshold := options.CharThreshold
	if charThreshold <= 0 {
		charThreshold = util.DefaultCharThreshold
	}

	nbTopCandidates := options.NbTopCandidates
	if nbTopCandidates <= 0 {
		nbTopCandidates = util.DefaultNTopCandidates
	}

	generateAriaTree := options.GenerateAriaTree

	// Find content candidates
	candidates := FindMainCandidates(doc, nbTopCandidates)
	var topCandidate *dom.VElement
	var articleContent *dom.VElement

	// Select the best candidate if any exist
	if len(candidates) > 0 {
		topCandidate = candidates[0] // Highest scoring candidate

		// Check if the candidate contains meaningful content
		textLength := len(GetInnerText(topCandidate, false))
		linkDensity := GetLinkDensity(topCandidate)

		// If the candidate has enough text and low link density, it's probably content
		if textLength >= charThreshold && linkDensity <= 0.5 {
			articleContent = topCandidate
		}
	}

	// Determine page type (forced or auto-detected)
	pageType := options.ForcedPageType
	if pageType == "" {
		// If we found content, it's probably an article
		if articleContent != nil {
			pageType = PageTypeArticle
		} else {
			pageType = ClassifyPageType(doc, candidates, charThreshold, "")
		}
	}

	// Get metadata
	title := GetArticleTitle(doc)
	byline := GetArticleByline(doc)

	// Detect structural elements if needed (for ARTICLE type but no content found)
	var header *dom.VElement
	var footer *dom.VElement
	var otherSignificantNodes []*dom.VElement

	if pageType == PageTypeArticle && articleContent == nil {
		header, footer, otherSignificantNodes = FindStructuralElements(doc)
	}

	// Generate AriaTree if requested or if no content was found
	var ariaTree *AriaTree
	if generateAriaTree || (articleContent == nil && pageType == PageTypeArticle) {
		// AriaTree generation would be implemented here
		// For now, we'll leave it as nil
		ariaTree = nil
	}

	// Create and return the article
	return ReadabilityArticle{
		Title:                 title,
		Byline:                byline,
		Root:                  articleContent,
		NodeCount:             CountNodes(articleContent),
		PageType:              pageType,
		Header:                header,
		Footer:                footer,
		OtherSignificantNodes: otherSignificantNodes,
		AriaTree:              ariaTree,
	}
}

// FindStructuralElements detects header, footer, and other significant structural elements in a document.
// This is particularly useful for pages that are classified as articles but where the main content
// extraction fails to meet the threshold. It uses semantic tags, ARIA roles, and common class/ID patterns
// to identify important page structures.
//
// Parameters:
//   - doc: The parsed HTML document
//
// Returns:
//   - header: The identified page header element, if found
//   - footer: The identified page footer element, if found
//   - otherSignificantNodes: Other semantically significant elements found in the document
func FindStructuralElements(doc *dom.VDocument) (
	header *dom.VElement,
	footer *dom.VElement,
	otherSignificantNodes []*dom.VElement,
) {
	body := doc.Body

	// 1. Look for header candidates
	headerTags := GetElementsByTagName(doc.DocumentElement, "header")
	if len(headerTags) == 1 {
		header = headerTags[0]
	} else {
		// Look for role="banner" or common ID/class names
		allElements := GetElementsByTagName(body, "*")
		for _, el := range allElements {
			role := strings.ToLower(GetAttribute(el, "role"))
			id := strings.ToLower(el.ID())
			className := strings.ToLower(el.ClassName())

			if role == "banner" ||
				id == "header" ||
				id == "masthead" ||
				strings.Contains(className, "header") ||
				strings.Contains(className, "masthead") {
				// Prefer elements closer to the body (higher in the DOM)
				if header == nil || (el.Parent() == body && header.Parent() != body) {
					header = el
				}
			}
		}
	}

	// 2. Look for footer candidates
	footerTags := GetElementsByTagName(doc.DocumentElement, "footer")
	if len(footerTags) == 1 {
		footer = footerTags[0]
	} else {
		// Look for role="contentinfo" or common ID/class names
		allElements := GetElementsByTagName(body, "*")
		// Search from the bottom of the DOM as footers are typically at the bottom
		for i := len(allElements) - 1; i >= 0; i-- {
			el := allElements[i]
			role := strings.ToLower(GetAttribute(el, "role"))
			id := strings.ToLower(el.ID())
			className := strings.ToLower(el.ClassName())

			if role == "contentinfo" ||
				id == "footer" ||
				id == "colophon" ||
				strings.Contains(className, "footer") ||
				strings.Contains(className, "site-info") {
				// Only set if not already found
				if footer == nil {
					// Exclude footers inside headers
					isInsideHeader := false
					current := el
					for current != nil && current != body {
						if current == header {
							isInsideHeader = true
							break
						}
						current = current.Parent()
					}
					if !isInsideHeader {
						footer = el
					}
				}
			}
		}
	}

	// 3. Find other significant nodes (<main>, <article>, <section>, <aside>, <nav>, etc.)
	mainTags := GetElementsByTagName(body, "main")
	articleTags := GetElementsByTagName(body, "article")
	sectionTags := GetElementsByTagName(body, "section")
	asideTags := GetElementsByTagName(body, "aside")
	navTags := GetElementsByTagName(body, "nav")

	potentialNodes := []*dom.VElement{}
	potentialNodes = append(potentialNodes, mainTags...)
	potentialNodes = append(potentialNodes, articleTags...)
	potentialNodes = append(potentialNodes, sectionTags...)
	potentialNodes = append(potentialNodes, asideTags...)
	potentialNodes = append(potentialNodes, navTags...)

	// Add elements with significant class names or IDs
	AddSignificantElementsByClassOrId(body, &potentialNodes)

	// Filter out nodes inside header or footer
	for _, node := range potentialNodes {
		// Check if node is inside header or footer
		isInsideHeaderOrFooter := false
		current := node
		for current != nil && current != body {
			if current == header || current == footer {
				isInsideHeaderOrFooter = true
				break
			}
			current = current.Parent()
		}

		// Check if node is already in the list
		alreadyIncluded := false
		for _, n := range otherSignificantNodes {
			if n == node {
				alreadyIncluded = true
				break
			}
		}

		if !isInsideHeaderOrFooter && !alreadyIncluded {
			// Check if node is visible and has significant content
			if IsProbablyVisible(node) && (IsSignificantNode(node) || IsSemanticTag(node)) {
				otherSignificantNodes = append(otherSignificantNodes, node)
			}
		}
	}

	return header, footer, otherSignificantNodes
}

// AddSignificantElementsByClassOrId detects elements with meaningful class names or IDs
// and adds them to the potentialNodes slice. This helps identify content containers
// that might not use semantic HTML tags but follow common naming conventions.
//
// Parameters:
//   - body: The body element to search within
//   - potentialNodes: A pointer to a slice where identified elements will be added
func AddSignificantElementsByClassOrId(body *dom.VElement, potentialNodes *[]*dom.VElement) {
	allElements := GetElementsByTagName(body, "*")

	// Patterns for significant class names or IDs
	significantPatterns := []string{
		"content",
		"main",
		"article",
		"post",
		"entry",
		"body",
		"text",
		"story",
		"container",
		"wrapper",
		"page",
		"blog",
		"section",
	}

	for _, el := range allElements {
		className := strings.ToLower(el.ClassName())
		id := strings.ToLower(el.ID())
		combinedString := className + " " + id

		// Check if element has a significant class name or ID
		for _, pattern := range significantPatterns {
			if strings.Contains(combinedString, pattern) {
				// Check if element is already in the list
				alreadyIncluded := false
				for _, n := range *potentialNodes {
					if n == el {
						alreadyIncluded = true
						break
					}
				}

				if !alreadyIncluded {
					*potentialNodes = append(*potentialNodes, el)
				}
				break
			}
		}
	}
}

// min returns the smaller of x or y.
// A simple utility function for integer comparison.
func min(x, y int) int {
	if x < y {
		return x
	}
	return y
}

// minFloat returns the smaller of x or y.
// A simple utility function for float64 comparison.
func minFloat(x, y float64) float64 {
	if x < y {
		return x
	}
	return y
}

// FindMainCandidates detects nodes that are likely to be the main content candidates, sorted by score.
// It implements the core scoring algorithm of readability, analyzing elements based on
// content length, tag types, class names, and other heuristics to identify the most
// likely content containers.
//
// Parameters:
//   - doc: The parsed HTML document
//   - nbTopCandidates: The number of top candidates to return
//
// Returns:
//   - A slice of the top N candidate elements, sorted by score in descending order
func FindMainCandidates(doc *dom.VDocument, nbTopCandidates int) []*dom.VElement {
	// Use default value if nbTopCandidates is not provided
	if nbTopCandidates <= 0 {
		nbTopCandidates = util.DefaultNTopCandidates
	}

	// 1. First, look for semantic tags (simple method)
	semanticTags := []string{"article", "main"}
	for _, tag := range semanticTags {
		elements := GetElementsByTagName(doc.DocumentElement, tag)
		if len(elements) == 1 {
			// If a single semantic tag is found, return it as the only candidate
			return []*dom.VElement{elements[0]}
		}
	}

	// 2. Scoring-based detection
	body := doc.Body
	candidates := []*dom.VElement{}
	elementsToScore := []*dom.VElement{}

	// Collect elements to score
	for _, tag := range util.DefaultTagsToScore {
		elements := GetElementsByTagName(body, tag)
		elementsToScore = append(elementsToScore, elements...)
	}

	// Score each element
	for _, elementToScore := range elementsToScore {
		// Ignore elements with less than 25 characters
		innerText := GetInnerText(elementToScore, false)
		if len(innerText) < 25 {
			continue
		}

		// Get ancestor elements (up to 3 levels)
		ancestors := GetNodeAncestors(elementToScore, 3)
		if len(ancestors) == 0 {
			continue
		}

		// Calculate base score
		contentScore := 1.0                                                            // Base points
		contentScore += float64(len(util.Regexps.Commas.FindAllString(innerText, -1))) // Number of commas
		contentScore += float64(min(len(innerText)/100, 3))                            // Text length (max 3 points)

		// Add score to ancestor elements
		for level, ancestor := range ancestors {
			if ancestor.GetReadabilityData() == nil {
				InitializeNode(ancestor)
				candidates = append(candidates, ancestor)
			}

			// Decrease score for deeper levels
			scoreDivider := 1
			if level == 1 {
				scoreDivider = 2
			} else if level >= 2 {
				scoreDivider = level * 3
			}

			if ancestor.GetReadabilityData() != nil {
				ancestor.GetReadabilityData().ContentScore += contentScore / float64(scoreDivider)
			}
		}
	}

	// Score and select candidates
	type scoredCandidate struct {
		element *dom.VElement
		score   float64
	}
	scoredCandidates := []scoredCandidate{}

	for _, candidate := range candidates {
		// Adjust score based on link density
		if candidate.GetReadabilityData() != nil {
			linkDensity := GetLinkDensity(candidate)
			candidate.GetReadabilityData().ContentScore *= (1.0 - linkDensity)

			// Also consider text density
			// Elements with high text density are more likely to contain more text content
			textDensity := GetTextDensity(candidate)
			if textDensity > 0 {
				// Slightly increase the score for higher text density (up to 10%)
				candidate.GetReadabilityData().ContentScore *= (1.0 + minFloat(textDensity/10.0, 0.1))
			}

			// Check parent node score - the parent might be a better candidate
			currentCandidate := candidate
			parentOfCandidate := currentCandidate.Parent()
			for parentOfCandidate != nil && strings.ToLower(parentOfCandidate.TagName) != "body" {
				if parentOfCandidate.GetReadabilityData() != nil && currentCandidate.GetReadabilityData() != nil &&
					parentOfCandidate.GetReadabilityData().ContentScore > currentCandidate.GetReadabilityData().ContentScore {
					currentCandidate = parentOfCandidate
				}
				parentOfCandidate = parentOfCandidate.Parent()
			}

			// Avoid adding duplicates if parent check resulted in the same element
			// Also ensure readability property exists before accessing contentScore
			if currentCandidate.GetReadabilityData() != nil {
				isDuplicate := false
				for _, sc := range scoredCandidates {
					if sc.element == currentCandidate {
						isDuplicate = true
						break
					}
				}
				if !isDuplicate {
					scoredCandidates = append(scoredCandidates, scoredCandidate{
						element: currentCandidate,
						score:   currentCandidate.GetReadabilityData().ContentScore,
					})
				}
			}
		}
	}

	// Sort candidates by score in descending order
	// Using a simple bubble sort for clarity (can be optimized if needed)
	for i := 0; i < len(scoredCandidates)-1; i++ {
		for j := 0; j < len(scoredCandidates)-i-1; j++ {
			if scoredCandidates[j].score < scoredCandidates[j+1].score {
				scoredCandidates[j], scoredCandidates[j+1] = scoredCandidates[j+1], scoredCandidates[j]
			}
		}
	}

	// Return top N candidates
	topCandidates := []*dom.VElement{}
	for i := 0; i < min(len(scoredCandidates), nbTopCandidates); i++ {
		topCandidates = append(topCandidates, scoredCandidates[i].element)
	}

	// Return body if no candidate is found and body exists
	if len(topCandidates) == 0 && doc.Body != nil {
		return []*dom.VElement{doc.Body}
	}

	return topCandidates
}

// IsProbablyContent determines content probability (simplified version similar to isProbablyReaderable).
// It checks various properties of an element to determine if it's likely to contain
// meaningful content, including visibility, class/ID patterns, text length, and link density.
//
// Parameters:
//   - element: The element to evaluate
//
// Returns:
//   - true if the element is likely to contain meaningful content, false otherwise
func IsProbablyContent(element *dom.VElement) bool {
	// Visibility check
	if !IsProbablyVisible(element) {
		return false
	}

	// Check class name and ID
	className := element.ClassName()
	id := element.ID()
	matchString := className + " " + id

	if util.Regexps.UnlikelyCandidates.MatchString(matchString) &&
		!util.Regexps.OkMaybeItsACandidate.MatchString(matchString) {
		return false
	}

	// Check text length
	textLength := len(GetInnerText(element, false))
	if textLength < 140 {
		return false
	}

	// Check link density
	linkDensity := GetLinkDensity(element)
	if linkDensity > 0.5 {
		return false
	}

	// Check text density
	// If text density is extremely low, it's unlikely to be the main content
	textDensity := GetTextDensity(element)
	return textDensity >= 0.1
}

// InitializeNode initializes a node with a readability score.
// It sets an initial score based on the tag name and adjusts it based on class name and ID.
// This is a key part of the content scoring algorithm, establishing baseline scores
// for different HTML elements.
//
// Parameters:
//   - node: The element to initialize with a readability score
func InitializeNode(node *dom.VElement) {
	// Create a new ReadabilityData with initial score of 0
	node.SetReadabilityData(&dom.ReadabilityData{
		ContentScore: 0,
	})

	// Initial score based on tag name (case-insensitive)
	switch strings.ToLower(node.TagName) {
	case "div":
		node.GetReadabilityData().ContentScore += 5
	case "pre", "td", "blockquote":
		node.GetReadabilityData().ContentScore += 3
	case "address", "ol", "ul", "dl", "dd", "dt", "li", "form":
		node.GetReadabilityData().ContentScore -= 3
	case "h1", "h2", "h3", "h4", "h5", "h6", "th":
		node.GetReadabilityData().ContentScore -= 5
	}

	// Score adjustment based on class name and ID
	node.GetReadabilityData().ContentScore += GetClassWeight(node)
}

// CreateExtractor creates a custom extractor function with specific options.
// This is useful when you want to reuse the same extraction configuration multiple times.
// The returned function can be called with HTML strings to extract content using the
// predefined options.
//
// Parameters:
//   - options: The readability options to use for all extractions
//
// Returns:
//   - A function that takes an HTML string and returns a ReadabilityArticle and error
func CreateExtractor(options ReadabilityOptions) func(string) (ReadabilityArticle, error) {
	return func(html string) (ReadabilityArticle, error) {
		return ExtractMozilla(html, options)
	}
}

// GetClassWeight calculates a score adjustment based on the class name and ID of an element.
// It returns a positive score for elements likely to contain content and a negative score for elements
// likely to be noise. This helps the algorithm prioritize content-rich elements and
// deprioritize elements that typically contain non-content material.
//
// Parameters:
//   - node: The element to calculate a class weight for
//
// Returns:
//   - A float64 score adjustment (positive for likely content, negative for likely noise)
func GetClassWeight(node *dom.VElement) float64 {
	var weight float64 = 0

	// Check class name
	className := node.ClassName()
	if className != "" {
		if util.Regexps.Negative.MatchString(className) {
			weight -= 25
		}
		if util.Regexps.Positive.MatchString(className) {
			weight += 25
		}
	}

	// Check ID
	id := node.ID()
	if id != "" {
		if util.Regexps.Negative.MatchString(id) {
			weight -= 25
		}
		if util.Regexps.Positive.MatchString(id) {
			weight += 25
		}
	}

	return weight
}

// URL shape patterns used by page-type classification. Compiled once so the
// hot path never recompiles them.
var (
	digitOnlyPattern    = regexp.MustCompile(`^\d+$`)
	alphaNumericPattern = regexp.MustCompile(`^[a-zA-Z0-9-_]+$`)
	hasDigitPattern     = regexp.MustCompile(`\d`)
	alphaOnlyPattern    = regexp.MustCompile(`^[a-zA-Z-_]+$`)
	topLevelPattern     = regexp.MustCompile(`^https?://[^/]+/?$`)
	userPagePattern     = regexp.MustCompile(`^https?://[^/]+/[^/]+/?$`)
	threeDepthPattern   = regexp.MustCompile(`^https?://[^/]+/[^/]+/[^/]+/[^/]*$`)
)

// ClassifyPageType classifies a document as an article or other type of page.
// It uses various heuristics including URL pattern, semantic tags, text length,
// link density, and more to determine the page type. This classification helps
// the extraction process decide how to handle different types of content.
//
// Parameters:
//   - doc: The parsed HTML document
//   - candidates: The list of content candidates found by the scoring algorithm
//   - charThreshold: The minimum character threshold for article content
//   - url: The URL of the page (optional, used for URL pattern analysis)
//
// Returns:
//   - PageType: Either PageTypeArticle or PageTypeOther
func ClassifyPageType(
	doc *dom.VDocument,
	candidates []*dom.VElement,
	charThreshold int,
	url string,
) PageType {
	// If charThreshold is not provided, use the default
	if charThreshold <= 0 {
		charThreshold = util.DefaultCharThreshold
	}

	// URL-pattern checks: a strong signal wins when the URL is provided.
	if url != "" {
		if strings.Contains(url, "/articles/") {
			// Only treat it as an article when content candidates exist.
			if len(candidates) > 0 {
				return PageTypeArticle
			}
			return PageTypeOther
		}

		// A trailing segment that looks like a hash, sequence number or UUID
		// (not an ordinary word) is likely an article ID.
		urlParts := strings.Split(url, "/")
		lastPart := urlParts[len(urlParts)-1]

		// Strip a trailing extension such as ".html".
		lastPartWithoutExt := strings.Split(lastPart, ".")[0]

		// Digits only, or alphanumerics with at least one digit and five or
		// more characters, look like an article ID.
		if digitOnlyPattern.MatchString(lastPartWithoutExt) || // digits only
			(alphaNumericPattern.MatchString(lastPartWithoutExt) && // alphanumeric only
				hasDigitPattern.MatchString(lastPartWithoutExt) && // at least one digit
				len(lastPartWithoutExt) >= 5) { // five or more characters
			// Only treat it as an article when content candidates exist.
			if len(candidates) > 0 {
				return PageTypeArticle
			}
			return PageTypeOther
		}

		// Top-level domains and user pages are likely OTHER.
		if topLevelPattern.MatchString(url) || userPagePattern.MatchString(url) {
			// Exception: clearly article-like content with long text and low
			// link density.
			if len(candidates) > 0 {
				textLength := GetInnerText(candidates[0], false)
				if len(textLength) > charThreshold*2 && GetLinkDensity(candidates[0]) < 0.3 {
					return PageTypeArticle
				}
			}
			return PageTypeOther
		}
	}

	// No candidates means OTHER.
	if len(candidates) == 0 {
		return PageTypeOther
	}

	topCandidate := candidates[0]

	// 1. ページ構造の分析
	// 見出し数をカウント
	h1Elements := GetElementsByTagName(doc.Body, "h1")
	h2Elements := GetElementsByTagName(doc.Body, "h2")
	h3Elements := GetElementsByTagName(doc.Body, "h3")
	headingCount := len(h1Elements) + len(h2Elements) + len(h3Elements)

	// 画像数をカウント
	imgElements := GetElementsByTagName(doc.Body, "img")
	imageCount := len(imgElements)

	// リンク数をカウント
	aElements := GetElementsByTagName(doc.Body, "a")
	linkCount := len(aElements)

	// 記事リスト要素をカウント
	articleElements := GetElementsByTagName(doc.Body, "article")
	listItemElements := GetElementsByTagName(doc.Body, "li")

	// カード要素をカウント
	cardElements := []*dom.VElement{}
	for _, child := range doc.Body.Children {
		if childElem, ok := child.(*dom.VElement); ok {
			className := strings.ToLower(childElem.ClassName())
			if strings.Contains(className, "card") ||
				strings.Contains(className, "item") ||
				strings.Contains(className, "entry") {
				cardElements = append(cardElements, childElem)
			}
		}
	}

	listElementCount := len(articleElements) + len(listItemElements) + len(cardElements)

	// 2. トップページの特徴を検出
	// - 多数の記事/カードリスト要素
	// - 多数のリンク
	// - 多数の画像
	// - 見出しが少ない、または多すぎる
	hasIndexPageCharacteristics :=
		listElementCount > 10 || // 多数のリスト要素
			(linkCount > 50 && imageCount > 20) || // 多数のリンクと画像
			headingCount > 10 ||
			headingCount == 0 // 見出しが多すぎるか、まったくない

	if hasIndexPageCharacteristics {
		// トップページの特徴が強い場合は OTHER
		return PageTypeOther
	}

	// 3. セマンティックタグの確認 + テキスト長チェック
	isSemanticTag := IsSemanticTag(topCandidate)

	if isSemanticTag {
		textLength := GetInnerText(topCandidate, false)
		linkDensity := GetLinkDensity(topCandidate)

		// セマンティックタグでも、テキスト長が短すぎる場合は OTHER
		if len(textLength) >= charThreshold/2 && linkDensity <= 0.5 {
			// 記事リスト要素が多い場合は OTHER
			if listElementCount > 10 {
				return PageTypeOther
			}
			return PageTypeArticle
		}

		// テキスト長が非常に短い場合は OTHER
		if len(textLength) < 100 {
			return PageTypeOther
		}
	}

	// 4. テキスト長とリンク密度の確認
	textLength := GetInnerText(topCandidate, false)
	linkDensity := GetLinkDensity(topCandidate)

	// 記事の特徴: 十分なテキスト長、低いリンク密度、適切な見出し数
	if len(textLength) >= charThreshold &&
		linkDensity <= 0.5 &&
		headingCount >= 1 &&
		headingCount <= 10 {
		return PageTypeArticle
	}

	// 5. 候補のスコア差を確認（平衡性）
	if len(candidates) >= 2 {
		topScore := 0.0
		if topCandidate.GetReadabilityData() != nil {
			topScore = topCandidate.GetReadabilityData().ContentScore
		}

		secondScore := 0.0
		if candidates[1].GetReadabilityData() != nil {
			secondScore = candidates[1].GetReadabilityData().ContentScore
		}

		scoreRatio := 1.0
		if topScore > 0 {
			scoreRatio = secondScore / topScore
		}

		if scoreRatio > 0.8 {
			// 候補が平衡している場合、リンク密度と全体のリンク数を確認
			bodyTextLength := len(GetInnerText(doc.Body, false))
			var bodyLinkDensity float64 = 0
			if bodyTextLength > 0 {
				bodyLinkDensity = float64(linkCount) / float64(bodyTextLength)
			}

			// リンク密度が高い場合は OTHER（リスト/インデックスページの可能性）
			if bodyLinkDensity > 0.25 || linkDensity > 0.3 {
				return PageTypeOther
			}
		}
	}

	// 6. 全体のリンク数と本文の比率を確認
	bodyTextLength := len(GetInnerText(doc.Body, false))

	// リンクが多く、本文が少ない場合は OTHER
	if linkCount > 30 && bodyTextLength < int(float64(charThreshold)*1.5) {
		return PageTypeOther
	}

	// 7. 最終判定
	// ある程度のテキスト量があり、リンク密度が低い場合は ARTICLE
	if len(textLength) >= 140 && linkDensity <= 0.5 {
		// 記事リスト要素が多い場合は OTHER
		if listElementCount > 10 {
			return PageTypeOther
		}
		return PageTypeArticle
	}

	// それ以外の場合は OTHER
	return PageTypeOther
}

// IsSignificantNode determines if a node is semantically significant.
// This includes elements like header, footer, main, article, etc.
// Significant nodes are important structural elements that help understand
// the page's organization even when the main content extraction fails.
//
// Parameters:
//   - node: The element to check
//
// Returns:
//   - true if the node is semantically significant, false otherwise
func IsSignificantNode(node *dom.VElement) bool {
	// Check tag name
	tagName := strings.ToLower(node.TagName)
	if tagName == "header" || tagName == "footer" || tagName == "main" ||
		tagName == "article" || tagName == "aside" || tagName == "nav" {
		return true
	}

	// Check role attribute
	role := strings.ToLower(GetAttribute(node, "role"))
	if role == "banner" || role == "contentinfo" || role == "main" ||
		role == "navigation" || role == "complementary" {
		return true
	}

	// Check class and ID
	className := strings.ToLower(node.ClassName())
	id := strings.ToLower(node.ID())

	// Common class/id patterns for significant elements
	significantPatterns := []string{
		"header", "footer", "main", "content", "article", "navigation",
		"nav", "sidebar", "menu", "banner", "mainContent", "mainContainer",
	}

	for _, pattern := range significantPatterns {
		if strings.Contains(className, pattern) || strings.Contains(id, pattern) {
			return true
		}
	}

	return false
}

// IsSemanticTag checks if an element is a semantic tag or contains semantic tags.
// Semantic tags include main, article, and elements with content-related classes/IDs.
// These tags provide structural meaning to the content and are strong indicators
// of meaningful content areas.
//
// Parameters:
//   - element: The element to check
//
// Returns:
//   - true if the element is or contains semantic tags, false otherwise
func IsSemanticTag(element *dom.VElement) bool {
	// Check if the element itself is a semantic tag
	tagName := strings.ToLower(element.TagName)
	if tagName == "main" || tagName == "article" {
		return true
	}

	// Check class and ID for content indicators
	className := strings.ToLower(element.ClassName())
	id := strings.ToLower(element.ID())
	if strings.Contains(className, "content") || strings.Contains(id, "content") {
		return true
	}

	// Check if any child elements are semantic tags
	for _, child := range element.Children {
		if childElem, ok := child.(*dom.VElement); ok {
			childTagName := strings.ToLower(childElem.TagName)
			if childTagName == "main" || childTagName == "article" {
				return true
			}
		}
	}

	return false
}

// GetExpectedPageTypeByUrl determines the expected page type based on URL patterns.
// This is a helper function that can be used before full page analysis to get
// a preliminary classification based solely on URL patterns.
//
// Parameters:
//   - url: The URL of the page to analyze
//
// Returns:
//   - PageType: Either PageTypeArticle or PageTypeOther based on URL patterns
func GetExpectedPageTypeByUrl(url string) PageType {
	// URL-pattern classification: article-like URLs get ARTICLE, everything
	// else OTHER.
	if strings.Contains(url, "/articles/") {
		return PageTypeArticle
	}

	// Paths at least three levels deep (three slashes after the host).
	if threeDepthPattern.MatchString(url) {
		return PageTypeArticle
	}

	// A trailing segment that looks like a hash, sequence number or UUID is
	// likely an article ID.
	urlParts := strings.Split(url, "/")
	lastPart := urlParts[len(urlParts)-1]

	// Strip a trailing extension such as ".html".
	lastPartWithoutExt := strings.Split(lastPart, ".")[0]

	// Digits only, or alphanumerics with at least one digit and five or more
	// characters, look like an article ID.
	if digitOnlyPattern.MatchString(lastPartWithoutExt) || // digits only
		(alphaNumericPattern.MatchString(lastPartWithoutExt) && // alphanumeric only
			hasDigitPattern.MatchString(lastPartWithoutExt) && // at least one digit
			len(lastPartWithoutExt) >= 5) { // five or more characters
		return PageTypeArticle
	}

	// Top-level pages, user pages, etc.
	return PageTypeOther
}

// AnalyzeUrlPattern analyzes the pattern of the URL's last part.
// This is a helper function for debugging and understanding URL patterns.
// It categorizes the last part of a URL into patterns like "numeric only",
// "alphanumeric", etc.
//
// Parameters:
//   - url: The URL to analyze
//
// Returns:
//   - A string describing the pattern of the URL's last part
func AnalyzeUrlPattern(url string) string {
	urlParts := strings.Split(url, "/")
	lastPart := urlParts[len(urlParts)-1]

	// Strip a trailing extension such as ".html".
	lastPartWithoutExt := strings.Split(lastPart, ".")[0]

	if lastPartWithoutExt == "" {
		return "no trailing segment"
	}

	if digitOnlyPattern.MatchString(lastPartWithoutExt) {
		return "digits only (" + lastPartWithoutExt + ")"
	}

	if alphaNumericPattern.MatchString(lastPartWithoutExt) && hasDigitPattern.MatchString(lastPartWithoutExt) {
		return "mixed alphanumeric (" + lastPartWithoutExt + ")"
	}

	if alphaOnlyPattern.MatchString(lastPartWithoutExt) {
		return "letters only (" + lastPartWithoutExt + ")"
	}

	return "other (" + lastPartWithoutExt + ")"
}

// List of semantic tags to remove (lowercase)
var tagsToRemove = []string{
	"aside",    // Supplementary information not directly related to the main content, like sidebars
	"nav",      // Navigation menus
	"header",   // Page headers
	"footer",   // Page footers
	"script",   // JavaScript
	"style",    // CSS
	"noscript", // Alternative content for when JavaScript is disabled
	"iframe",   // Embedded frames (e.g., ads, social media widgets)
	"form",     // Form elements (e.g., login forms)
	"button",   // Button elements
	"object",   // Embedded objects
	"embed",    // Embedded content
	"applet",   // Old embedded Java applets
	"map",      // Image maps
	"dialog",   // Dialog boxes
	// "audio",  // Audio players
	// "video",  // Video players
	// Excluded because they might be necessary for the main content
	// "figure",  // Figures (with captions)
	// "canvas",  // Canvas elements
	// "details", // Collapsible details information
}

// Patterns for class names or ID names likely indicating ads
var adPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)ad-`),
	regexp.MustCompile(`(?i)^ad$`),
	regexp.MustCompile(`(?i)^ads$`),
	regexp.MustCompile(`(?i)advert`),
	regexp.MustCompile(`(?i)banner`),
	regexp.MustCompile(`(?i)sponsor`),
	regexp.MustCompile(`(?i)promo`),
	regexp.MustCompile(`(?i)google-ad`),
	regexp.MustCompile(`(?i)adsense`),
	regexp.MustCompile(`(?i)doubleclick`),
	regexp.MustCompile(`(?i)amazon`),
	regexp.MustCompile(`(?i)affiliate`),
	regexp.MustCompile(`(?i)commercial`),
	regexp.MustCompile(`(?i)paid`),
	regexp.MustCompile(`(?i)shopping`),
	regexp.MustCompile(`(?i)recommendation`),
}

// PreprocessDocument removes noise elements from the document.
// This includes removing semantic tags, unnecessary tags, and ad elements.
// Preprocessing is an important step to clean up the document before content extraction.
//
// Parameters:
//   - doc: The parsed HTML document to preprocess
//
// Returns:
//   - The same document after preprocessing (for method chaining)
func PreprocessDocument(doc *dom.VDocument) *dom.VDocument {
	// 1. Remove semantic tags and unnecessary tags
	removeUnwantedTags(doc)

	// 2. Remove ad elements
	removeAds(doc)

	return doc
}

// removeUnwantedTags removes unwanted tags from the document.
// This removes elements that are unlikely to contain main content, such as
// navigation, scripts, styles, and other non-content elements.
//
// Parameters:
//   - doc: The document to process
func removeUnwantedTags(doc *dom.VDocument) {
	for _, tagName := range tagsToRemove {
		elements := dom.GetElementsByTagName(doc.DocumentElement, tagName)

		// Remove elements from their parent
		for _, element := range elements {
			if parent := element.Parent(); parent != nil {
				for i, child := range parent.Children {
					if child == element {
						parent.Children = append(parent.Children[:i], parent.Children[i+1:]...)
						break
					}
				}
			}
		}
	}
}

// removeAds removes ad elements from the document.
// This identifies and removes elements that are likely to be advertisements
// based on class names, IDs, and other attributes.
//
// Parameters:
//   - doc: The document to process
func removeAds(doc *dom.VDocument) {
	// Get all elements under body
	allElements := dom.GetElementsByTagName(doc.Body, "*")

	// Remove elements that seem to be ads
	for _, element := range allElements {
		if isLikelyAd(element) && element.Parent() != nil {
			parent := element.Parent()
			for i, child := range parent.Children {
				if child == element {
					parent.Children = append(parent.Children[:i], parent.Children[i+1:]...)
					break
				}
			}
		}
	}
}

// isLikelyAd determines if an element is likely an ad.
// It checks various properties of an element to determine if it's likely
// to be an advertisement, including class names, IDs, and attributes.
//
// Parameters:
//   - element: The element to check
//
// Returns:
//   - true if the element is likely an advertisement, false otherwise
func isLikelyAd(element *dom.VElement) bool {
	// Check class name and ID
	className := element.ClassName()
	id := element.ID()
	combinedString := className + " " + id

	// Check if it matches ad patterns
	for _, pattern := range adPatterns {
		if pattern.MatchString(combinedString) {
			return true
		}
	}

	// Check ad-related attributes
	if element.GetAttribute("role") == "advertisement" ||
		element.HasAttribute("data-ad") ||
		element.HasAttribute("data-ad-client") ||
		element.HasAttribute("data-ad-slot") {
		return true
	}

	return false
}

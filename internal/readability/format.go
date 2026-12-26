// Package readability provides functionality to extract readable content from HTML documents.
// It implements an algorithm similar to Mozilla's Readability.js to identify and extract
// the main content from web pages, removing clutter, navigation, ads, and other non-content elements.

package readability

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/malivvan/browser/internal/readability/dom"
)

// selfClosingTags is a set of HTML tags that are self-closing.
var selfClosingTags = map[string]bool{
	"area":   true,
	"base":   true,
	"br":     true,
	"col":    true,
	"embed":  true,
	"hr":     true,
	"img":    true,
	"input":  true,
	"link":   true,
	"meta":   true,
	"param":  true,
	"source": true,
	"track":  true,
	"wbr":    true,
}

// blockElements is a set of HTML tags that are block-level elements.
var blockElements = map[string]bool{
	"address":    true,
	"article":    true,
	"aside":      true,
	"blockquote": true,
	"details":    true,
	"dialog":     true,
	"dd":         true,
	"div":        true,
	"dl":         true,
	"dt":         true,
	"fieldset":   true,
	"figcaption": true,
	"figure":     true,
	"footer":     true,
	"form":       true,
	"h1":         true,
	"h2":         true,
	"h3":         true,
	"h4":         true,
	"h5":         true,
	"h6":         true,
	"header":     true,
	"hgroup":     true,
	"hr":         true,
	"li":         true,
	"main":       true,
	"nav":        true,
	"ol":         true,
	"p":          true,
	"pre":        true,
	"section":    true,
	"table":      true,
	"ul":         true,
}

// ToHTML generates HTML string from VElement, omitting span tags and class attributes.
// This produces a cleaner HTML representation of the extracted content by removing
// unnecessary styling and presentation elements.
//
// Parameters:
//   - element: The element to convert to HTML
//
// Returns:
//   - A string containing the HTML representation of the element
func ToHTML(element *dom.VElement) string {
	if element == nil {
		return ""
	}

	tagName := strings.ToLower(element.TagName)

	// Omit span tags, process children directly
	if tagName == "span" {
		var result strings.Builder
		for _, child := range element.Children {
			if text, ok := dom.AsVText(child); ok {
				result.WriteString(escapeHTML(text.TextContent))
			} else if elem, ok := dom.AsVElement(child); ok {
				result.WriteString(ToHTML(elem))
			}
		}
		return result.String()
	}

	// Generate attribute string, excluding 'class'. Keys are sorted so the
	// rendered HTML is deterministic across runs (map iteration is not).
	keys := make([]string, 0, len(element.Attributes))
	for key := range element.Attributes {
		if key != "class" { // Exclude class attribute
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var attrs strings.Builder
	for _, key := range keys {
		if attrs.Len() > 0 {
			attrs.WriteString(" ")
		}
		attrs.WriteString(key)
		attrs.WriteString("=\"")
		attrs.WriteString(escapeHTML(element.Attributes[key]))
		attrs.WriteString("\"")
	}

	// For self-closing tags
	if selfClosingTags[tagName] && len(element.Children) == 0 {
		if attrs.Len() > 0 {
			return "<" + tagName + " " + attrs.String() + "/>"
		}
		return "<" + tagName + "/>"
	}

	// Start tag
	var result strings.Builder
	if attrs.Len() > 0 {
		result.WriteString("<" + tagName + " " + attrs.String() + ">")
	} else {
		result.WriteString("<" + tagName + ">")
	}

	// Process child elements
	for _, child := range element.Children {
		if text, ok := dom.AsVText(child); ok {
			result.WriteString(escapeHTML(text.TextContent))
		} else if elem, ok := dom.AsVElement(child); ok {
			result.WriteString(ToHTML(elem))
		}
	}

	// End tag
	result.WriteString("</" + tagName + ">")

	return result.String()
}

// escapeHTML escapes HTML special characters.
// This prevents XSS and other security issues when outputting HTML content.
//
// Parameters:
//   - str: The string to escape
//
// Returns:
//   - The escaped string with HTML special characters replaced with entities
func escapeHTML(str string) string {
	result := strings.ReplaceAll(str, "&", "&amp;")         // Must be first
	result = strings.ReplaceAll(result, "\u00a0", "&nbsp;") // Handle non-breaking space
	result = strings.ReplaceAll(result, "<", "&lt;")
	result = strings.ReplaceAll(result, ">", "&gt;")
	result = strings.ReplaceAll(result, "\"", "&quot;")
	result = strings.ReplaceAll(result, "'", "&#039;")
	return result
}

// Stringify converts VElement to a readable string format.
// Removes tags while applying line breaks considering block and inline elements.
// Aligns all text to the shallowest indent.
// Merges consecutive line breaks into one.
//
// Parameters:
//   - element: The element to convert to a string
//
// Returns:
//   - A plain text representation of the element's content
func Stringify(element *dom.VElement) string {
	if element == nil {
		return ""
	}

	tagName := strings.ToLower(element.TagName)
	isBlock := blockElements[tagName]

	// Handle special tags
	if tagName == "br" {
		return "\n"
	}

	if tagName == "hr" {
		return "\n----------\n"
	}

	var result strings.Builder

	// Insert line break before block elements
	if isBlock {
		result.WriteString("\n")
	}

	// Process child elements
	for _, child := range element.Children {
		if text, ok := dom.AsVText(child); ok {
			// Append text node directly
			trimmedText := strings.TrimSpace(text.TextContent)
			if trimmedText != "" {
				result.WriteString(trimmedText)
				result.WriteString(" ")
			}
		} else if elem, ok := dom.AsVElement(child); ok {
			// Recursively process element nodes
			childResult := Stringify(elem)

			// Add the child result to our result
			result.WriteString(childResult)

			// Add a space after the child content if it doesn't end with a space or newline
			if len(childResult) > 0 &&
				!strings.HasSuffix(childResult, " ") &&
				!strings.HasSuffix(childResult, "\n") {
				result.WriteString(" ")
			}
		}
	}

	// Remove trailing space
	resultStr := result.String()
	if len(resultStr) > 0 && resultStr[len(resultStr)-1] == ' ' {
		resultStr = resultStr[:len(resultStr)-1]
	}

	// Insert line break after block elements
	if isBlock {
		resultStr += "\n"
	}

	// Merge consecutive line breaks into one
	resultStr = strings.ReplaceAll(resultStr, "\n\n", "\n")
	for strings.Contains(resultStr, "\n\n") {
		resultStr = strings.ReplaceAll(resultStr, "\n\n", "\n")
	}

	return resultStr
}

// FormatDocument formats the entire document.
// Merges consecutive line breaks into one, removes extra line breaks at the beginning and end.
// This produces a cleaner, more readable text output.
//
// Parameters:
//   - text: The text to format
//
// Returns:
//   - The formatted text
func FormatDocument(text string) string {
	// Merge consecutive line breaks
	result := text
	for strings.Contains(result, "\n\n") {
		result = strings.ReplaceAll(result, "\n\n", "\n")
	}

	// Remove leading line breaks
	result = strings.TrimLeft(result, "\n")

	// Remove trailing line breaks
	result = strings.TrimRight(result, "\n")

	// Remove leading/trailing whitespace
	return strings.TrimSpace(result)
}

// ExtractTextContent extracts text content from VElement.
// This returns only the text nodes' content, without any HTML formatting.
//
// Parameters:
//   - element: The element to extract text from
//
// Returns:
//   - A string containing all text content from the element and its descendants
func ExtractTextContent(element *dom.VElement) string {
	if element == nil {
		return ""
	}

	var result strings.Builder
	for _, child := range element.Children {
		if text, ok := dom.AsVText(child); ok {
			result.WriteString(text.TextContent)
		} else if elem, ok := dom.AsVElement(child); ok {
			result.WriteString(ExtractTextContent(elem))
		}
	}
	return result.String()
}

// CountNodes counts the number of nodes within a VElement.
// This includes the element itself and all its descendants (both elements and text nodes).
//
// Parameters:
//   - element: The element to count nodes for
//
// Returns:
//   - The total number of nodes
func CountNodes(element *dom.VElement) int {
	if element == nil {
		return 0
	}

	// Count itself as 1
	count := 1

	// Recursively count child elements
	for _, child := range element.Children {
		if elem, ok := dom.AsVElement(child); ok {
			count += CountNodes(elem)
		} else {
			// Count text nodes as 1
			count++
		}
	}

	return count
}

// Markdown rendering patterns, compiled once instead of per call.
var (
	markdownEscapePattern    = regexp.MustCompile(`([*_\[\]\\` + "`" + `])`)
	markdownTrailingSpace    = regexp.MustCompile(`\s$`)
	markdownLeadingSpace     = regexp.MustCompile(`^\s`)
	markdownPunctuation      = regexp.MustCompile(`[.,!?;:)]`)
	markdownWhitespaceRun    = regexp.MustCompile(`[ \t]+`)
	markdownBacktickRun      = regexp.MustCompile("`+")
	markdownOnlyBackticks    = regexp.MustCompile("^`+$")
	markdownLangPattern      = regexp.MustCompile(`language-([a-zA-Z0-9_-]+)`)
	markdownTrimCodeEdges    = regexp.MustCompile(`^\s*\n|\s+$`)
	markdownTrailingNewlines = regexp.MustCompile(`\n+$`)
	markdownBlankLines       = regexp.MustCompile(`\n{3,}`)
)

// escapeMarkdown escapes Markdown special characters in text.
// This ensures that special characters like asterisks and underscores are
// treated as literal characters rather than Markdown formatting.
//
// Parameters:
//   - text: The text to escape
//
// Returns:
//   - The escaped text with Markdown special characters escaped
func escapeMarkdown(text string) string {
	// Decode common HTML entities first
	decodedText := text
	decodedText = strings.ReplaceAll(decodedText, "&amp;", "&")
	decodedText = strings.ReplaceAll(decodedText, "&lt;", "<")
	decodedText = strings.ReplaceAll(decodedText, "&gt;", ">")
	decodedText = strings.ReplaceAll(decodedText, "&quot;", "\"")
	decodedText = strings.ReplaceAll(decodedText, "&#039;", "'")
	decodedText = strings.ReplaceAll(decodedText, "&nbsp;", " ")

	// Escape Markdown special characters
	return markdownEscapePattern.ReplaceAllString(decodedText, `\$1`)
}

// joinMarkdownParts joins an array of markdown strings, adding spaces where needed between inline elements/text.
// This handles the spacing between elements intelligently, avoiding double spaces
// and ensuring proper spacing around punctuation.
//
// Parameters:
//   - parts: An array of Markdown string parts to join
//
// Returns:
//   - A single Markdown string with proper spacing
func joinMarkdownParts(parts []string) string {
	var result strings.Builder

	for _, part := range parts {
		// Skip parts that are effectively empty after potential whitespace collapsing
		if part == "" || strings.TrimSpace(part) == "" {
			continue
		}

		if result.Len() == 0 {
			// For the first part, just add it
			result.WriteString(part)
		} else {
			// Check if previous result ends with whitespace
			endsWithWhitespace := markdownTrailingSpace.MatchString(result.String())
			// Check if current part starts with whitespace
			startsWithWhitespace := markdownLeadingSpace.MatchString(part)

			if !endsWithWhitespace && !startsWithWhitespace {
				// Don't add space if current part starts with punctuation
				firstChar := ""
				if len(part) > 0 {
					firstChar = string(part[0])
				}
				if !markdownPunctuation.MatchString(firstChar) {
					result.WriteString(" ") // Add a single space
				}
			}
			result.WriteString(part)
		}
	}

	return result.String()
}

// getAllTextContent recursively gets all text content from a node.
// This extracts all text content from a node and its descendants,
// which is useful for code blocks and other elements where formatting
// should be preserved.
//
// Parameters:
//   - node: The node to extract text from
//
// Returns:
//   - A string containing all text content
func getAllTextContent(node dom.VNode) string {
	if textNode, ok := dom.AsVText(node); ok {
		return textNode.TextContent
	}

	if elementNode, ok := dom.AsVElement(node); ok {
		var result strings.Builder
		for _, child := range elementNode.Children {
			result.WriteString(getAllTextContent(child))
		}
		return result.String()
	}

	return ""
}

// convertNodeToMarkdown converts a VNode to Markdown string (recursive).
// This is the core function for HTML to Markdown conversion, handling
// different HTML elements appropriately to produce well-formatted Markdown.
//
// Parameters:
//   - node: The node to convert
//   - parentTagName: The tag name of the parent node
//   - depth: The current depth in the document tree
//   - isFirstChild: Whether this node is the first child of its parent
//
// Returns:
//   - A Markdown string representation of the node
func convertNodeToMarkdown(node dom.VNode, parentTagName string, depth int, isFirstChild bool) string {
	if textNode, ok := dom.AsVText(node); ok {
		if parentTagName == "pre" || parentTagName == "code" {
			return textNode.TextContent // Keep raw text
		}
		// Replace sequences of space/tab with a single space
		text := markdownWhitespaceRun.ReplaceAllString(textNode.TextContent, " ")
		if text == "" {
			return ""
		}
		return escapeMarkdown(text)
	}

	elementNode, ok := dom.AsVElement(node)
	if !ok {
		return ""
	}

	tagName := strings.ToLower(elementNode.TagName)

	// Check if element is block
	isBlock := map[string]bool{
		"p": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
		"ul": true, "ol": true, "li": true, "pre": true, "blockquote": true, "hr": true,
		"table": true, "div": true,
	}[tagName]

	// Process children, store results in an array
	childrenResults := []string{}
	for i, child := range elementNode.Children {
		isCurrentChildFirst := i == 0
		childResult := convertNodeToMarkdown(child, tagName, func() int {
			if tagName == "ul" || tagName == "ol" || tagName == "blockquote" {
				return depth + 1
			}
			return depth
		}(), isCurrentChildFirst)
		childrenResults = append(childrenResults, childResult)
	}

	// Join children results using the helper function for smart spacing
	childrenMarkdown := joinMarkdownParts(childrenResults)

	// Trim children's markdown for block elements
	trimmedChildren := strings.TrimSpace(childrenMarkdown)

	switch tagName {
	// Headings
	case "h1":
		return fmt.Sprintf("# %s\n\n", trimmedChildren)
	case "h2":
		return fmt.Sprintf("## %s\n\n", trimmedChildren)
	case "h3":
		return fmt.Sprintf("### %s\n\n", trimmedChildren)
	case "h4":
		return fmt.Sprintf("#### %s\n\n", trimmedChildren)
	case "h5":
		return fmt.Sprintf("##### %s\n\n", trimmedChildren)
	case "h6":
		return fmt.Sprintf("###### %s\n\n", trimmedChildren)

	case "p":
		if trimmedChildren == "" {
			return ""
		}
		return fmt.Sprintf("%s\n\n", trimmedChildren)

	// Inline elements
	case "strong", "b":
		return fmt.Sprintf("**%s**", childrenMarkdown)
	case "em", "i":
		return fmt.Sprintf("*%s*", childrenMarkdown)
	case "code":
		if parentTagName != "pre" {
			// Inline code
			codeContent := childrenMarkdown

			// Find all backtick sequences to determine delimiter
			backtickMatches := markdownBacktickRun.FindAllString(codeContent, -1)
			longestSequence := 0
			for _, match := range backtickMatches {
				if len(match) > longestSequence {
					longestSequence = len(match)
				}
			}
			delimiter := strings.Repeat("`", longestSequence+1)

			// Check if content consists only of backticks
			if markdownOnlyBackticks.MatchString(codeContent) && len(codeContent) >= len(delimiter) {
				delimiter = strings.Repeat("`", len(codeContent)+1)
			}

			// Determine if padding is needed
			startsOrEndsWithBacktick := strings.HasPrefix(codeContent, "`") || strings.HasSuffix(codeContent, "`")
			consistsOnlyOfBackticks := markdownOnlyBackticks.MatchString(codeContent)
			isEmptyOrWhitespace := strings.TrimSpace(codeContent) == ""
			needsPadding := startsOrEndsWithBacktick || consistsOnlyOfBackticks || isEmptyOrWhitespace

			// Apply padding if needed
			finalContent := codeContent
			if needsPadding {
				finalContent = " " + codeContent + " "
			}

			return delimiter + finalContent + delimiter
		}
		// Code inside pre: Return raw content
		return childrenMarkdown

	case "pre":
		codeChild := func() *dom.VElement {
			for _, child := range elementNode.Children {
				if childElement, ok := dom.AsVElement(child); ok && strings.ToLower(childElement.TagName) == "code" {
					return childElement
				}
			}
			return nil
		}()

		// Get all text content recursively
		rawCodeContent := ""
		if codeChild != nil {
			rawCodeContent = getAllTextContent(codeChild)
		} else {
			rawCodeContent = getAllTextContent(elementNode)
		}

		// Extract language class
		lang := ""
		if codeChild != nil {
			classAttr := codeChild.Attributes["class"]
			langMatch := markdownLangPattern.FindStringSubmatch(classAttr)
			if len(langMatch) > 1 {
				lang = langMatch[1]
			}
		}

		// Clean code content
		cleanedCodeContent := markdownTrimCodeEdges.ReplaceAllString(rawCodeContent, "")

		// Special handling for markdown code blocks
		if lang == "markdown" || lang == "md" {
			return fmt.Sprintf("````%s\n%s\n````", lang, cleanedCodeContent)
		}

		// Regular code block
		return fmt.Sprintf("```%s\n%s\n```", lang, cleanedCodeContent)

	case "blockquote":
		content := strings.TrimSpace(childrenMarkdown)
		if content == "" {
			return ""
		}
		lines := strings.Split(content, "\n")
		quotedLines := []string{}
		for _, line := range lines {
			if strings.TrimSpace(line) == "" {
				quotedLines = append(quotedLines, ">")
			} else {
				quotedLines = append(quotedLines, "> "+line)
			}
		}
		return strings.Join(quotedLines, "\n") + "\n\n"

	case "ul", "ol":
		// Process only li children
		listItems := []string{}
		for _, child := range elementNode.Children {
			if childElement, ok := dom.AsVElement(child); ok && strings.ToLower(childElement.TagName) == "li" {
				childResult := convertNodeToMarkdown(childElement, tagName, depth+1, false)
				if strings.TrimSpace(childResult) != "" {
					listItems = append(listItems, childResult)
				}
			}
		}

		if len(listItems) == 0 {
			return ""
		}

		// Join list items
		listContent := strings.Join(listItems, "\n")

		// Indent the entire list block based on depth
		if depth > 1 {
			listIndent := strings.Repeat("  ", depth-1)
			indentedLines := []string{}
			for _, line := range strings.Split(listContent, "\n") {
				if strings.TrimSpace(line) != "" {
					indentedLines = append(indentedLines, listIndent+line)
				} else {
					indentedLines = append(indentedLines, line)
				}
			}
			listContent = strings.Join(indentedLines, "\n")
		}

		return listContent + "\n\n"

	case "li":
		// Determine marker based on parent
		marker := "-"
		if parentTagName == "ol" {
			marker = "1."
		}

		// Process children, separating main content from nested lists
		mainContentParts := []string{}
		nestedListParts := []string{}

		for _, child := range elementNode.Children {
			if childElement, ok := dom.AsVElement(child); ok {
				childTagName := strings.ToLower(childElement.TagName)
				if childTagName == "ul" || childTagName == "ol" {
					nestedListMd := convertNodeToMarkdown(childElement, tagName, depth+1, false)
					if nestedListMd != "" {
						nestedListParts = append(nestedListParts, markdownTrailingNewlines.ReplaceAllString(nestedListMd, ""))
					}
				} else {
					mainContentParts = append(mainContentParts, convertNodeToMarkdown(childElement, tagName, depth, false))
				}
			} else {
				mainContentParts = append(mainContentParts, convertNodeToMarkdown(child, tagName, depth, false))
			}
		}

		// Join main content parts and trim
		mainContent := strings.TrimSpace(joinMarkdownParts(mainContentParts))

		// Format: Marker + Space + Content
		result := fmt.Sprintf("%s %s", marker, mainContent)

		// Append nested lists
		if len(nestedListParts) > 0 {
			if mainContent != "" {
				result += "\n"
			}
			result += strings.Join(nestedListParts, "\n")
		}

		return result

	case "a":
		href := elementNode.Attributes["href"]
		// Clean link content
		linkContent := strings.TrimSpace(strings.ReplaceAll(childrenMarkdown, "\n", " "))

		// Special handling for image links
		if len(elementNode.Children) == 1 {
			if childElement, ok := dom.AsVElement(elementNode.Children[0]); ok && strings.ToLower(childElement.TagName) == "img" {
				alt := childElement.Attributes["alt"]
				src := childElement.Attributes["src"]

				// Use alt if available, otherwise use src
				displayText := src
				if strings.TrimSpace(alt) != "" {
					displayText = alt
				}

				return fmt.Sprintf("[%s](%s)", displayText, href)
			}
		}

		// Regular link
		return fmt.Sprintf("[%s](%s)", linkContent, href)

	case "img":
		alt := escapeMarkdown(elementNode.Attributes["alt"])
		src := elementNode.Attributes["src"]
		title := ""
		if titleAttr, ok := elementNode.Attributes["title"]; ok && titleAttr != "" {
			title = fmt.Sprintf(` "%s"`, escapeMarkdown(titleAttr))
		}

		// If parent is an anchor, just return alt or src
		if parentTagName == "a" {
			if strings.TrimSpace(alt) != "" {
				return alt
			}
			return src
		}

		// Regular image
		return fmt.Sprintf("![%s](%s%s)", alt, src, title)

	case "hr":
		return "---\n\n"

	case "br":
		return "  \n"

	case "table":
		var headerRow []string
		var bodyRows [][]string
		maxColumns := 0

		// Find thead and tbody
		var thead, tbody *dom.VElement
		for _, child := range elementNode.Children {
			if childElement, ok := dom.AsVElement(child); ok {
				childTagName := strings.ToLower(childElement.TagName)
				switch childTagName {
				case "thead":
					thead = childElement
				case "tbody":
					tbody = childElement
				}
			}
		}

		// Process cell content
		processCell := func(cell *dom.VElement) string {
			return strings.TrimSpace(convertNodeToMarkdown(cell, strings.ToLower(cell.TagName), depth+1, false))
		}

		// Process header row
		if thead != nil {
			for _, child := range thead.Children {
				if trElement, ok := dom.AsVElement(child); ok && strings.ToLower(trElement.TagName) == "tr" {
					for _, thChild := range trElement.Children {
						if thElement, ok := dom.AsVElement(thChild); ok && strings.ToLower(thElement.TagName) == "th" {
							headerRow = append(headerRow, processCell(thElement))
						}
					}
					maxColumns = max(maxColumns, len(headerRow))
					break // Only process the first tr
				}
			}
		}

		// Process body rows
		rowsContainer := tbody
		if rowsContainer == nil {
			rowsContainer = elementNode
		}

		for _, child := range rowsContainer.Children {
			if trElement, ok := dom.AsVElement(child); ok && strings.ToLower(trElement.TagName) == "tr" {
				var row []string
				for _, tdChild := range trElement.Children {
					if tdElement, ok := dom.AsVElement(tdChild); ok {
						tdTagName := strings.ToLower(tdElement.TagName)
						if tdTagName == "td" || tdTagName == "th" {
							row = append(row, processCell(tdElement))
						}
					}
				}
				bodyRows = append(bodyRows, row)
				maxColumns = max(maxColumns, len(row))
			}
		}

		// Build Markdown table string
		var tableMd strings.Builder
		separator := strings.Join(func() []string {
			sep := make([]string, maxColumns)
			for i := range sep {
				sep[i] = "---"
			}
			return sep
		}(), " | ")

		if len(headerRow) > 0 {
			// Pad header row if needed
			for len(headerRow) < maxColumns {
				headerRow = append(headerRow, "")
			}
			tableMd.WriteString("| " + strings.Join(headerRow, " | ") + " |\n")
			tableMd.WriteString("| " + separator + " |\n")
		} else if len(bodyRows) > 0 && maxColumns > 0 {
			tableMd.WriteString("| " + separator + " |\n")
		}

		for _, row := range bodyRows {
			// Pad row if needed
			for len(row) < maxColumns {
				row = append(row, "")
			}
			tableMd.WriteString("| " + strings.Join(row, " | ") + " |\n")
		}

		if tableMd.Len() > 0 {
			return strings.TrimSpace(tableMd.String()) + "\n\n"
		}
		return ""

	// Ignored tags
	case "script", "style", "nav", "aside", "header", "footer", "form",
		"button", "iframe", "object", "embed", "applet", "link", "meta",
		"title", "svg":
		return ""

	// Default: Render children for unknown/other tags
	default:
		if isBlock {
			if trimmedChildren != "" {
				return trimmedChildren + "\n\n"
			}
			return ""
		}
		// Assume inline or unknown
		return childrenMarkdown
	}
}

// ToMarkdown converts a VElement to a Markdown string.
// This is the main entry point for HTML to Markdown conversion,
// which produces a well-formatted Markdown document from an HTML element.
//
// Parameters:
//   - element: The HTML element to convert to Markdown
//
// Returns:
//   - A Markdown string representation of the element
func ToMarkdown(element *dom.VElement) string {
	if element == nil {
		return ""
	}

	// Start conversion from the root element
	markdown := convertNodeToMarkdown(element, "", 0, true)

	// Final cleanup
	markdown = strings.TrimSpace(markdown)

	// Normalize block spacing: Replace 3 or more newlines with exactly two
	markdown = markdownBlankLines.ReplaceAllString(markdown, "\n\n")

	return markdown
}

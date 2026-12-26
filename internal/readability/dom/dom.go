// Package dom provides virtual DOM structures and operations for HTML parsing and manipulation.

package dom

import (
	"regexp"
	"strings"
)

// normalizeRegexp is used to normalize whitespace in text
var normalizeRegexp = regexp.MustCompile(`\s{2,}`)

// GetElementsByTagName returns all elements with the specified tag name(s) in the element tree.
// If tagName is "*", it returns all elements.
func GetElementsByTagName(element *VElement, tagName string) []*VElement {
	return getElementsByTagNameInternal(element, []string{strings.ToLower(tagName)})
}

// GetElementsByTagNames returns all elements with any of the specified tag names in the element tree.
func GetElementsByTagNames(element *VElement, tagNames []string) []*VElement {
	// Convert all tag names to lowercase for case-insensitive matching
	lowerTagNames := make([]string, len(tagNames))
	for i, tag := range tagNames {
		lowerTagNames[i] = strings.ToLower(tag)
	}
	return getElementsByTagNameInternal(element, lowerTagNames)
}

// getElementsByTagNameInternal is the internal implementation for GetElementsByTagName and GetElementsByTagNames.
func getElementsByTagNameInternal(element *VElement, tagNames []string) []*VElement {
	var result []*VElement

	// Check if this element matches (using lowercase)
	for _, tag := range tagNames {
		if tag == "*" || tag == element.TagName {
			result = append(result, element)
			break
		}
	}

	// Recursively check child elements
	for _, child := range element.Children {
		if childElement, ok := AsVElement(child); ok {
			result = append(result, getElementsByTagNameInternal(childElement, tagNames)...)
		}
	}

	return result
}

// IsProbablyVisible checks if an element is likely to be visible based on its attributes.
func IsProbablyVisible(node *VElement) bool {
	style := node.GetAttribute("style")
	hidden := node.HasAttribute("hidden")
	ariaHidden := node.GetAttribute("aria-hidden") == "true"

	return !strings.Contains(style, "display: none") &&
		!strings.Contains(style, "visibility: hidden") &&
		!hidden &&
		!ariaHidden
}

// GetNodeAncestors returns the ancestor elements of a node up to a specified depth.
// If maxDepth is less than or equal to 0, all ancestors are returned.
func GetNodeAncestors(node *VElement, maxDepth int) []*VElement {
	ancestors := make([]*VElement, 0)
	currentNode := node.Parent()
	depth := 0

	for currentNode != nil && (maxDepth <= 0 || depth < maxDepth) {
		ancestors = append(ancestors, currentNode)
		currentNode = currentNode.Parent()
		depth++
	}

	return ancestors
}

// CreateElement creates a new element with the given tag name.
func CreateElement(tagName string) *VElement {
	return NewVElement(strings.ToLower(tagName))
}

// CreateTextNode creates a new text node with the given content.
func CreateTextNode(content string) *VText {
	return NewVText(content)
}

// GetAttribute gets the value of an attribute on an element.
// Returns an empty string if the attribute doesn't exist.
func GetAttribute(element *VElement, name string) string {
	return element.GetAttribute(name)
}

// HasAncestorTag checks if a node has an ancestor with the specified tag name.
// If maxDepth is less than or equal to 0, all ancestors are checked.
func HasAncestorTag(node VNode, tagName string, maxDepth int) bool {
	tagName = strings.ToLower(tagName)
	depth := 0

	var currentNode *VElement
	if element, ok := AsVElement(node); ok {
		currentNode = element.Parent()
	} else if text, ok := AsVText(node); ok {
		currentNode = text.Parent()
	} else {
		return false
	}

	for currentNode != nil {
		if maxDepth > 0 && depth >= maxDepth {
			return false
		}

		if currentNode.TagName == tagName {
			return true
		}

		currentNode = currentNode.Parent()
		depth++
	}

	return false
}

// GetInnerText returns the inner text of an element or text node.
// If normalizeSpaces is true, consecutive whitespace is normalized to a single space.
func GetInnerText(node VNode, normalizeSpaces bool) string {
	var text string

	switch n := node.(type) {
	case *VText:
		text = n.TextContent
	case *VElement:
		for i, child := range n.Children {
			// Add space between text nodes if not the first child
			if i > 0 && text != "" {
				text += " "
			}

			if childText, ok := AsVText(child); ok {
				text += childText.TextContent
			} else if childElement, ok := AsVElement(child); ok {
				childText := GetInnerText(childElement, false)
				if childText != "" {
					text += childText
				}
			}
		}
	}

	text = strings.TrimSpace(text)

	if normalizeSpaces {
		text = normalizeRegexp.ReplaceAllString(text, " ")
	}

	return text
}

// GetLinkDensity calculates the ratio of link text to all text in an element.
// Returns a value between 0 and 1, where higher values indicate more links.
func GetLinkDensity(element *VElement) float64 {
	textLength := len(GetInnerText(element, true))
	if textLength == 0 {
		return 0
	}

	var linkLength int
	links := GetElementsByTagName(element, "a")

	for _, link := range links {
		href := link.GetAttribute("href")
		coefficient := 1.0
		if strings.HasPrefix(href, "#") {
			coefficient = 0.3
		}
		linkLength += int(float64(len(GetInnerText(link, true))) * coefficient)
	}

	return float64(linkLength) / float64(textLength)
}

// GetTextDensity calculates the ratio of text to child elements in an element.
// Returns a value where higher values indicate more text-dense content.
func GetTextDensity(element *VElement) float64 {
	text := GetInnerText(element, true)
	textLength := len(text)
	if textLength == 0 {
		return 0
	}

	var childElementCount int
	for _, child := range element.Children {
		if _, ok := AsVElement(child); ok {
			childElementCount++
		}
	}

	if childElementCount == 0 {
		childElementCount = 1
	}

	return float64(textLength) / float64(childElementCount)
}

// VNodeType represents the type of a virtual DOM node.
type VNodeType string

const (
	// ElementNode represents an HTML element node.
	ElementNode VNodeType = "element"
	// TextNode represents a text node.
	TextNode VNodeType = "text"
)

// ReadabilityData stores readability-specific information for a node.
type ReadabilityData struct {
	ContentScore float64
}

// VNode is the interface for all virtual DOM nodes.
type VNode interface {
	// Type returns the node type.
	Type() VNodeType
	// Parent returns the parent element of this node, or nil if it has no parent.
	Parent() *VElement
	// SetParent sets the parent element of this node.
	SetParent(parent *VElement)
	// GetReadabilityData returns the readability-specific data for this node.
	GetReadabilityData() *ReadabilityData
	// SetReadabilityData sets the readability-specific data for this node.
	SetReadabilityData(data *ReadabilityData)
}

// baseNode implements common functionality for all node types.
type baseNode struct {
	nodeType        VNodeType
	parent          *VElement
	readabilityData *ReadabilityData
}

// Type returns the node type.
func (n *baseNode) Type() VNodeType {
	return n.nodeType
}

// Parent returns the parent element of this node.
func (n *baseNode) Parent() *VElement {
	return n.parent
}

// SetParent sets the parent element of this node.
func (n *baseNode) SetParent(parent *VElement) {
	n.parent = parent
}

// GetReadabilityData returns the readability-specific data for this node.
func (n *baseNode) GetReadabilityData() *ReadabilityData {
	return n.readabilityData
}

// SetReadabilityData sets the readability-specific data for this node.
func (n *baseNode) SetReadabilityData(data *ReadabilityData) {
	n.readabilityData = data
}

// VText represents a text node in the virtual DOM.
type VText struct {
	baseNode
	TextContent string
}

// NewVText creates a new text node with the given text content.
func NewVText(textContent string) *VText {
	return &VText{
		baseNode: baseNode{
			nodeType: TextNode,
		},
		TextContent: textContent,
	}
}

// VElement represents an element node in the virtual DOM.
type VElement struct {
	baseNode
	TagName    string
	Attributes map[string]string
	Children   []VNode
}

// NewVElement creates a new element node with the given tag name.
func NewVElement(tagName string) *VElement {
	return &VElement{
		baseNode: baseNode{
			nodeType: ElementNode,
		},
		TagName:    tagName,
		Attributes: make(map[string]string),
		Children:   make([]VNode, 0),
	}
}

// ID returns the id attribute of this element, or an empty string if it has no id.
func (e *VElement) ID() string {
	return e.Attributes["id"]
}

// ClassName returns the class attribute of this element, or an empty string if it has no class.
func (e *VElement) ClassName() string {
	return e.Attributes["class"]
}

// AppendChild adds a child node to this element.
func (e *VElement) AppendChild(child VNode) {
	child.SetParent(e)
	e.Children = append(e.Children, child)
}

// SetAttribute sets an attribute on this element.
func (e *VElement) SetAttribute(name, value string) {
	e.Attributes[name] = value
}

// GetAttribute gets the value of an attribute on this element.
func (e *VElement) GetAttribute(name string) string {
	return e.Attributes[name]
}

// HasAttribute checks if this element has the specified attribute.
func (e *VElement) HasAttribute(name string) bool {
	_, ok := e.Attributes[name]
	return ok
}

// VDocument represents a virtual DOM document.
type VDocument struct {
	DocumentElement *VElement
	Body            *VElement
	BaseURI         string
	DocumentURI     string
}

// NewVDocument creates a new virtual DOM document with the given document element and body.
func NewVDocument(documentElement, body *VElement) *VDocument {
	return &VDocument{
		DocumentElement: documentElement,
		Body:            body,
	}
}

// IsVElement checks if a node is a VElement.
func IsVElement(node VNode) bool {
	return node != nil && node.Type() == ElementNode
}

// AsVElement attempts to convert a VNode to a VElement.
// Returns the VElement and true if successful, otherwise nil and false.
func AsVElement(node VNode) (*VElement, bool) {
	if IsVElement(node) {
		return node.(*VElement), true
	}
	return nil, false
}

// IsVText checks if a node is a VText.
func IsVText(node VNode) bool {
	return node != nil && node.Type() == TextNode
}

// AsVText attempts to convert a VNode to a VText.
// Returns the VText and true if successful, otherwise nil and false.
func AsVText(node VNode) (*VText, bool) {
	if IsVText(node) {
		return node.(*VText), true
	}
	return nil, false
}

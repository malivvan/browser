package readability

import (
	"strings"
	"testing"

	"github.com/malivvan/browser/internal/readability/dom"
)

func parseTestDoc(t *testing.T, htmlContent string) *dom.VDocument {
	t.Helper()
	doc, err := ParseHTML(htmlContent, "https://example.test/")
	if err != nil {
		t.Fatalf("ParseHTML: %v", err)
	}
	return doc
}

func firstTag(t *testing.T, doc *dom.VDocument, tag string) *dom.VElement {
	t.Helper()
	found := GetElementsByTagName(doc.DocumentElement, tag)
	if len(found) == 0 {
		t.Fatalf("no <%s> in document", tag)
	}
	return found[0]
}

func TestGetAriaRoleExplicitAndImplicit(t *testing.T) {
	cases := []struct {
		name string
		html string
		tag  string
		want string
	}{
		{"explicit", `<div role="Button">x</div>`, "div", "button"},
		{"link with href", `<a href="/x">x</a>`, "a", "link"},
		{"anchor without href", `<a name="x">x</a>`, "a", "generic"},
		{"button", `<button>x</button>`, "button", "button"},
		{"article", `<article>x</article>`, "article", "article"},
		{"aside", `<aside>x</aside>`, "aside", "complementary"},
		{"footer", `<footer>x</footer>`, "footer", "contentinfo"},
		{"header", `<header>x</header>`, "header", "banner"},
		{"nav", `<nav>x</nav>`, "nav", "navigation"},
		{"main", `<main>x</main>`, "main", "main"},
		{"heading", `<h2>x</h2>`, "h2", "heading"},
		{"img", `<img src="a.png" alt="a">`, "img", "img"},
		{"list", `<ul><li>x</li></ul>`, "ul", "list"},
		{"listitem", `<ul><li>x</li></ul>`, "li", "listitem"},
		{"table", `<table><tr><td>x</td></tr></table>`, "table", "table"},
		{"textarea", `<textarea>x</textarea>`, "textarea", "textbox"},
		{"select", `<select><option>a</option></select>`, "select", "combobox"},
		{"progress", `<progress value="1"></progress>`, "progress", "progressbar"},
		{"section", `<section>x</section>`, "section", "region"},
		{"form", `<form>x</form>`, "form", "form"},
		{"unknown tag", `<custom>x</custom>`, "custom", "generic"},
		{"input default", `<input>`, "input", "textbox"},
		{"input checkbox", `<input type="checkbox">`, "input", "checkbox"},
		{"input radio", `<input type="radio">`, "input", "radio"},
		{"input button", `<input type="button">`, "input", "button"},
		{"input search", `<input type="search">`, "input", "searchbox"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := parseTestDoc(t, `<!doctype html><html><body>`+tc.html+`</body></html>`)
			el := firstTag(t, doc, tc.tag)
			if got := GetAriaRole(el); got != tc.want {
				t.Fatalf("GetAriaRole(%s) = %q, want %q", tc.tag, got, tc.want)
			}
		})
	}
}

func TestGetAccessibleName(t *testing.T) {
	doc := parseTestDoc(t, `<!doctype html><html><body>
		<button aria-label="Close dialog">x</button>
		<img src="a.png" alt="A photo">
		<div title="Tooltip">ignored</div>
		<button>Save changes</button>
		<a href="/x">Read more</a>
		<h1>Page heading</h1>
		<p>A short paragraph.</p>
		<div>Another short div</div>
		<button>`+strings.Repeat("long text ", 10)+`</button>
	</body></html>`)

	buttons := GetElementsByTagName(doc.Body, "button")
	if len(buttons) != 3 {
		t.Fatalf("buttons = %d, want 3", len(buttons))
	}
	if got := GetAccessibleName(buttons[0]); got != "Close dialog" {
		t.Errorf("aria-label name = %q", got)
	}
	if got := GetAccessibleName(buttons[1]); got != "Save changes" {
		t.Errorf("button text name = %q", got)
	}
	if got := GetAccessibleName(buttons[2]); !strings.HasSuffix(got, "...") || len(got) != 50 {
		t.Errorf("long button name should be truncated to 50 chars, got %q (len %d)", got, len(got))
	}
	if got := GetAccessibleName(firstTag(t, doc, "img")); got != "A photo" {
		t.Errorf("img alt name = %q", got)
	}
	if got := GetAccessibleName(GetElementsByTagName(doc.Body, "div")[0]); got != "Tooltip" {
		t.Errorf("title name = %q", got)
	}
	if got := GetAccessibleName(firstTag(t, doc, "a")); got != "Read more" {
		t.Errorf("link name = %q", got)
	}
	if got := GetAccessibleName(firstTag(t, doc, "h1")); got != "Page heading" {
		t.Errorf("heading name = %q", got)
	}
	if got := GetAccessibleName(firstTag(t, doc, "p")); got != "A short paragraph." {
		t.Errorf("paragraph name = %q", got)
	}
	if got := GetAccessibleName(GetElementsByTagName(doc.Body, "div")[1]); got != "Another short div" {
		t.Errorf("div name = %q", got)
	}
	// A div with long text is not named by its content.
	long := dom.NewVElement("div")
	long.AppendChild(dom.NewVText(strings.Repeat("very long body text ", 10)))
	if got := GetAccessibleName(long); got != "" {
		t.Errorf("long div name = %q, want empty", got)
	}
	// A paragraph with too much text is not named either.
	longP := dom.NewVElement("p")
	longP.AppendChild(dom.NewVText(strings.Repeat("words ", 40)))
	if got := GetAccessibleName(longP); got != "" {
		t.Errorf("long p name = %q, want empty", got)
	}
}

func TestGetAriaNodeTypeMapping(t *testing.T) {
	cases := map[string]AriaNodeType{
		"banner":        AriaNodeTypeBanner,
		"complementary": AriaNodeTypeComplementary,
		"contentinfo":   AriaNodeTypeContentInfo,
		"form":          AriaNodeTypeForm,
		"main":          AriaNodeTypeMain,
		"navigation":    AriaNodeTypeNavigation,
		"region":        AriaNodeTypeRegion,
		"search":        AriaNodeTypeSearch,
		"article":       AriaNodeTypeArticle,
		"button":        AriaNodeTypeButton,
		"cell":          AriaNodeTypeCell,
		"checkbox":      AriaNodeTypeCheckbox,
		"columnheader":  AriaNodeTypeColumnHeader,
		"combobox":      AriaNodeTypeCombobox,
		"dialog":        AriaNodeTypeDialog,
		"figure":        AriaNodeTypeFigure,
		"grid":          AriaNodeTypeGrid,
		"gridcell":      AriaNodeTypeGridCell,
		"heading":       AriaNodeTypeHeading,
		"img":           AriaNodeTypeImg,
		"link":          AriaNodeTypeLink,
		"list":          AriaNodeTypeList,
		"listitem":      AriaNodeTypeListItem,
		"menuitem":      AriaNodeTypeMenuItem,
		"option":        AriaNodeTypeOption,
		"progressbar":   AriaNodeTypeProgressBar,
		"radio":         AriaNodeTypeRadio,
		"radiogroup":    AriaNodeTypeRadioGroup,
		"row":           AriaNodeTypeRow,
		"rowgroup":      AriaNodeTypeRowGroup,
		"rowheader":     AriaNodeTypeRowHeader,
		"searchbox":     AriaNodeTypeSearchBox,
		"separator":     AriaNodeTypeSeparator,
		"slider":        AriaNodeTypeSlider,
		"spinbutton":    AriaNodeTypeSpinButton,
		"switch":        AriaNodeTypeSwitch,
		"tab":           AriaNodeTypeTab,
		"table":         AriaNodeTypeTable,
		"tablist":       AriaNodeTypeTabList,
		"tabpanel":      AriaNodeTypeTabPanel,
		"textbox":       AriaNodeTypeTextBox,
	}
	for role, want := range cases {
		el := dom.NewVElement("div")
		el.SetAttribute("role", role)
		if got := GetAriaNodeType(el); got != want {
			t.Errorf("role %q -> %q, want %q", role, got, want)
		}
	}

	// A generic element with a text child is treated as text.
	generic := dom.NewVElement("span")
	generic.AppendChild(dom.NewVText("hello"))
	if got := GetAriaNodeType(generic); got != AriaNodeTypeText {
		t.Errorf("generic with text -> %q, want text", got)
	}
	// Unknown role falls back to generic.
	unknown := dom.NewVElement("div")
	unknown.SetAttribute("role", "nosuchrole")
	if got := GetAriaNodeType(unknown); got != AriaNodeTypeGeneric {
		t.Errorf("unknown role -> %q, want generic", got)
	}
}

func TestBuildAriaNodeCapturesStateAndProperties(t *testing.T) {
	doc := parseTestDoc(t, `<!doctype html><html><body>
		<main>
			<h2>Section heading</h2>
			<input type="checkbox" checked aria-label="Agree">
			<input type="radio" aria-checked="true" aria-label="Pick">
			<select aria-label="Choice" aria-expanded="true" disabled required>
				<option selected>One</option>
				<option>Two</option>
			</select>
			<input type="range" aria-label="Amount" aria-valuemin="1" aria-valuemax="10" aria-valuetext="five">
			<input type="range" aria-label="Other" min="2" max="8" value="4">
			<p>Visible paragraph</p>
			<p style="display: none">Hidden paragraph</p>
		</main>
	</body></html>`)

	main := firstTag(t, doc, "main")
	node := BuildAriaNode(main)
	if node.Type != AriaNodeTypeMain {
		t.Errorf("main node type = %q", node.Type)
	}

	var heading, checkbox, radio, selectNode, range1, range2 *AriaNode
	var find func(*AriaNode)
	find = func(n *AriaNode) {
		if n == nil {
			return
		}
		switch {
		case n.Type == AriaNodeTypeHeading && heading == nil:
			heading = n
		case n.Type == AriaNodeTypeCheckbox && checkbox == nil:
			checkbox = n
		case n.Type == AriaNodeTypeRadio && radio == nil:
			radio = n
		case n.Type == AriaNodeTypeCombobox && selectNode == nil:
			selectNode = n
		case n.Name == "Amount":
			range1 = n
		case n.Name == "Other":
			range2 = n
		}
		for _, c := range n.Children {
			find(c)
		}
	}
	find(node)

	if heading == nil || heading.Level != 2 || heading.Name != "Section heading" {
		t.Errorf("heading = %+v", heading)
	}
	if checkbox == nil || checkbox.Checked == nil || !*checkbox.Checked {
		t.Errorf("checkbox = %+v", checkbox)
	}
	if radio == nil || radio.Checked == nil || !*radio.Checked {
		t.Errorf("radio = %+v", radio)
	}
	if selectNode == nil {
		t.Fatal("select node missing")
	}
	if selectNode.Expanded == nil || !*selectNode.Expanded {
		t.Errorf("expanded = %v", selectNode.Expanded)
	}
	if selectNode.Disabled == nil || !*selectNode.Disabled {
		t.Errorf("disabled = %v", selectNode.Disabled)
	}
	if selectNode.Required == nil || !*selectNode.Required {
		t.Errorf("required = %v", selectNode.Required)
	}
	var option *AriaNode
	for _, child := range selectNode.Children {
		if child.Type == AriaNodeTypeOption {
			option = child
			break
		}
	}
	if option == nil || option.Selected == nil || !*option.Selected {
		t.Errorf("selected option = %+v", option)
	}
	if range1 == nil || range1.ValueMin == nil || *range1.ValueMin != 1 ||
		range1.ValueMax == nil || *range1.ValueMax != 10 || range1.ValueText != "five" {
		t.Errorf("aria range = %+v", range1)
	}
	if range2 == nil || range2.ValueMin == nil || *range2.ValueMin != 2 ||
		range2.ValueMax == nil || *range2.ValueMax != 8 || range2.ValueText != "4" {
		t.Errorf("html range = %+v", range2)
	}
	// The hidden paragraph is skipped.
	for _, child := range node.Children {
		if child.Name == "Hidden paragraph" {
			t.Errorf("hidden paragraph should not be in the tree")
		}
	}
}

func TestCompressAriaTreeMergesAndFlattens(t *testing.T) {
	if got := CompressAriaTree(nil); got != nil {
		t.Errorf("nil tree = %+v", got)
	}
	// Empty text leaf becomes a generic placeholder.
	emptyText := &AriaNode{Type: AriaNodeTypeText, Name: "   "}
	if got := CompressAriaTree(emptyText); got.Type != AriaNodeTypeGeneric {
		t.Errorf("empty text compress = %q, want generic", got.Type)
	}

	// Text node with one significant child merges names and returns the child.
	textWithMain := &AriaNode{
		Type: AriaNodeTypeText,
		Name: "Parent",
		Children: []*AriaNode{
			{Type: AriaNodeTypeMain},
		},
	}
	got := CompressAriaTree(textWithMain)
	if got.Type != AriaNodeTypeMain || got.Name != "Parent" {
		t.Errorf("text with significant child = %+v", got)
	}

	// Text node with only generic children lifts grandchildren.
	textWithGenerics := &AriaNode{
		Type: AriaNodeTypeText,
		Name: "Box",
		Children: []*AriaNode{
			{Type: AriaNodeTypeGeneric, Children: []*AriaNode{{Type: AriaNodeTypeText, Name: "Leaf"}}},
		},
	}
	got = CompressAriaTree(textWithGenerics)
	if got.Type != AriaNodeTypeText || got.Name != "Box Leaf" {
		t.Errorf("text with generic children = %+v", got)
	}

	// An unnamed generic parent with a single child is replaced by the child.
	genericParent := &AriaNode{
		Type: AriaNodeTypeGeneric,
		Children: []*AriaNode{
			{Type: AriaNodeTypeText, Name: "Inner"},
		},
	}
	got = CompressAriaTree(genericParent)
	if got.Type != AriaNodeTypeText || got.Name != "Inner" {
		t.Errorf("single child merge = %+v", got)
	}

	// Same-type chain merges names.
	sameType := &AriaNode{
		Type: AriaNodeTypeText,
		Name: "A",
		Children: []*AriaNode{
			{Type: AriaNodeTypeText, Name: "B"},
		},
	}
	got = CompressAriaTree(sameType)
	if got.Name != "A B" {
		t.Errorf("same-type merge name = %q", got.Name)
	}

	// Generic children under a significant node are flattened.
	significant := &AriaNode{
		Type: AriaNodeTypeMain,
		Children: []*AriaNode{
			{Type: AriaNodeTypeGeneric, Children: []*AriaNode{{Type: AriaNodeTypeText, Name: "Kept"}}},
		},
	}
	got = CompressAriaTree(significant)
	if len(got.Children) != 1 || got.Children[0].Name != "Kept" {
		t.Errorf("significant flatten = %+v", got.Children)
	}

	// Similar sibling types get grouped.
	groupParent := &AriaNode{
		Type: AriaNodeTypeMain,
		Children: []*AriaNode{
			{Type: AriaNodeTypeImg, Name: "One"},
			{Type: AriaNodeTypeImg, Name: "Two"},
			{Type: AriaNodeTypeText, Name: "First"},
			{Type: AriaNodeTypeText, Name: "Second"},
		},
	}
	got = CompressAriaTree(groupParent)
	if got == nil || len(got.Children) == 0 {
		t.Fatal("grouped tree empty")
	}

	// CountAriaNodes handles nil and nested trees.
	if CountAriaNodes(nil) != 0 {
		t.Errorf("nil count != 0")
	}
	tree := &AriaNode{Type: AriaNodeTypeMain, Children: []*AriaNode{
		{Type: AriaNodeTypeText}, {Type: AriaNodeTypeText},
	}}
	if CountAriaNodes(tree) != 3 {
		t.Errorf("count = %d, want 3", CountAriaNodes(tree))
	}
}

func TestBuildAriaTreeAndString(t *testing.T) {
	doc := parseTestDoc(t, `<!doctype html><html><body>
		<header><nav><a href="/home">Home</a></nav></header>
		<main>
			<article>
				<h1>Title of the article</h1>
				<p>Some readable text in the article body.</p>
				<button>Read more</button>
			</article>
		</main>
		<footer>Footer text</footer>
	</body></html>`)

	tree := BuildAriaTree(doc)
	if tree == nil || tree.Root == nil {
		t.Fatal("empty aria tree")
	}
	if tree.NodeCount != CountAriaNodes(tree.Root) {
		t.Errorf("NodeCount = %d, want %d", tree.NodeCount, CountAriaNodes(tree.Root))
	}
	out := AriaTreeToString(tree)
	if out == "" {
		t.Fatal("empty aria tree string")
	}
	if AriaTreeToString(nil) != "" {
		t.Error("nil tree should stringify to empty")
	}
	if AriaTreeToString(&AriaTree{}) != "" {
		t.Error("tree without root should stringify to empty")
	}

	// Properties render in the string form.
	min, max := 0.0, 10.0
	checked := true
	node := &AriaNode{
		Type: AriaNodeTypeCheckbox, Name: "Toggle", Role: "checkbox",
		Level: 2, Checked: &checked, Selected: &checked, Expanded: &checked,
		Disabled: &checked, Required: &checked,
		ValueMin: &min, ValueMax: &max, ValueText: "5",
		Children: []*AriaNode{{Type: AriaNodeTypeText, Name: "child"}},
	}
	var sb strings.Builder
	nodeToString(node, 0, &sb)
	text := sb.String()
	for _, want := range []string{"checkbox: Toggle", "level: 2", "checked: true", "selected: true", "expanded: true", "disabled: true", "required: true", "min: 0", "max: 10", "text: 5", "child"} {
		if !strings.Contains(text, want) {
			t.Errorf("node string missing %q:\n%s", want, text)
		}
	}
	nodeToString(nil, 0, &sb)
}

func TestIsInsignificantNode(t *testing.T) {
	if !isInsignificantNode(&AriaNode{Type: AriaNodeTypeGeneric}) {
		t.Error("empty generic node should be insignificant")
	}
	if isInsignificantNode(&AriaNode{Type: AriaNodeTypeGeneric, Name: "Named"}) {
		t.Error("named generic node should be significant")
	}
	if isInsignificantNode(&AriaNode{Type: AriaNodeTypeText, Children: []*AriaNode{{Type: AriaNodeTypeText}}}) {
		t.Error("node with children should be significant")
	}
}

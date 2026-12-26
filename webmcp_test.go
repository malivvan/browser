package browser_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	browser "github.com/malivvan/browser"
)

func TestDiscoverDeclaredToolsFromScriptTag(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><head><title>Shop</title></head><body>
<h1>Shop</h1>
<script type="application/webmcp+json" id="webmcp">{"tools":[{"name":"search_orders","description":"Search customer orders","inputSchema":{"type":"object","properties":{"q":{"type":"string"}}},"invoke":"searchOrders"}]}</script>
<script>window.searchOrders = (args) => ({ found: args.q || "" });</script>
</body></html>`)
	tools := page.DiscoveredTools()
	if len(tools) != 1 || tools[0].Name != "search_orders" {
		t.Fatalf("discovered = %+v", tools)
	}
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap, "WebMCP tools: search_orders") {
		t.Errorf("snapshot missing declared tools:\n%s", snap)
	}
	result, err := page.InvokeDeclaredTool(ctx, "search_orders", json.RawMessage(`{"q":"hats"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result), "hats") {
		t.Errorf("invoke result = %s", result)
	}
}

func TestDiscoverFromLinkManifest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"tools":[{"name":"get_cart","description":"Read the cart","invoke":"getCart"}]}`)
	}))
	defer server.Close()
	page := newMountedPage(t, fmt.Sprintf(`<!doctype html><html><head><title>Cart</title><link rel="webmcp" href="%s/manifest.json"></head><body><h1>Cart</h1></body></html>`, server.URL))
	tools := page.DiscoveredTools()
	if len(tools) != 1 || tools[0].Name != "get_cart" {
		t.Fatalf("discovered from link = %+v", tools)
	}
}

func TestInvalidManifestIsIgnored(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><script type="application/webmcp+json" id="webmcp">{not json</script><h1>No tools</h1></body></html>`)
	_ = ctx
	if tools := page.DiscoveredTools(); len(tools) != 0 {
		t.Fatalf("invalid manifest registered tools: %+v", tools)
	}
}

func TestManifestIsBounded(t *testing.T) {
	var tools []string
	for i := 0; i < 40; i++ {
		tools = append(tools, fmt.Sprintf(`{"name":"tool_%02d","description":"tool %d"}`, i, i))
	}
	// One tool carries an oversized schema and must be skipped.
	tools = append(tools, fmt.Sprintf(`{"name":"huge","description":"big","inputSchema":{"x":"%s"}}`, strings.Repeat("a", 9000)))
	manifest := `{"tools":[` + strings.Join(tools, ",") + `]}`
	page := newMountedPage(t, `<!doctype html><html><body><script type="application/webmcp+json" id="webmcp">`+manifest+`</script><h1>Many</h1></body></html>`)
	got := page.DiscoveredTools()
	if len(got) > 32 {
		t.Fatalf("discovered %d tools, want <= 32", len(got))
	}
	for _, tool := range got {
		if tool.Name == "huge" {
			t.Fatal("oversized schema tool was registered")
		}
	}
}

func TestDeclaredToolIsPreferredWhenItMatchesTheGoal(t *testing.T) {
	page := newMountedPage(t, `<!doctype html><html><body><script type="application/webmcp+json" id="webmcp">{"tools":[{"name":"search_orders","description":"Search customer orders by query"}]}</script><h1>Shop</h1></body></html>`)
	if match := page.BestDeclaredTool("search the customer orders for hats"); match == nil || match.Name != "search_orders" {
		t.Fatalf("match = %+v", match)
	}
	if match := page.BestDeclaredTool("write a poem about mountains"); match != nil {
		t.Fatalf("unexpected match = %+v", match)
	}
}

func TestSnapshotFallsBackToRefsWithoutWebMCP(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><button id="b">Go</button></body></html>`)
	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snap, "WebMCP tools:") {
		t.Errorf("snapshot mentioned WebMCP with no manifest:\n%s", snap)
	}
	if !strings.Contains(snap, "[ref=e") {
		t.Errorf("snapshot missing refs:\n%s", snap)
	}
}

var _ = context.Background

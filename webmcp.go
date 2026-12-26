package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	browser "github.com/malivvan/browser/bindings"
)

// DeclaredTool is one site-declared WebMCP tool discovered on the current page.
type DeclaredTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Invoke      string          `json:"invoke,omitempty"`
}

const (
	maxWebMCPTools       = 32
	maxWebMCPSchemaLen   = 8 * 1024
	maxWebMCPManifest    = 64 * 1024
	maxWebMCPDescription = 500
)

// DiscoveredTools returns the current page's discovered WebMCP tools.
func (p *Page) DiscoveredTools() []DeclaredTool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]DeclaredTool(nil), p.discovered...)
}

// discoverWebMCPLocked probes the page for a site-declared tool manifest: a
// <script type="application/webmcp+json" id="webmcp"> tag, window.__WEBMCP__ /
// navigator.webmcp, or a <link rel="webmcp" href="..."> fetched through the
// browser transport. The manifest is untrusted input: it is validated and
// bounded before any tool is registered.
func (p *Page) discoverWebMCPLocked(ctx context.Context, _ browser.Tab) {
	if p.engine == nil {
		return
	}
	p.discoverWebMCPContextLocked(ctx)
}

func (p *Page) discoverWebMCPContextLocked(ctx context.Context) {
	tab, err := p.tabLocked()
	if err != nil {
		return
	}
	raw, err := browser.Unwrap(tab.EvalBounded(ctx, `(() => {
		const script = document.querySelector('script[type="application/webmcp+json"]#webmcp, script[type="application/webmcp+json"]');
		if (script && script.textContent.trim()) return script.textContent;
		try {
			const manifest = window.__WEBMCP__ || (navigator && navigator.webmcp);
			if (manifest && typeof manifest === 'object' && manifest.tools) return JSON.stringify(manifest);
		} catch (_) {}
		return '';
	})()`, scriptMillis))
	if err != nil || strings.TrimSpace(raw) == "" {
		// Try a linked manifest.
		href, hrefErr := browser.Unwrap(tab.EvalBounded(ctx, `(() => {
			const link = document.querySelector('link[rel="webmcp"]');
			return link ? link.href : '';
		})()`, scriptMillis))
		if hrefErr == nil && strings.TrimSpace(href) != "" {
			if fetched := p.fetchWebMCPManifestLocked(ctx, strings.TrimSpace(href)); fetched != "" {
				raw = fetched
			}
		}
	}
	if strings.TrimSpace(raw) == "" {
		p.discovered = nil
		return
	}
	tools, ok := parseWebMCPManifest([]byte(raw))
	if !ok {
		p.discovered = nil
		return
	}
	p.discovered = tools
}

func (p *Page) fetchWebMCPManifestLocked(ctx context.Context, rawURL string) string {
	transport, err := p.m.transportFor(p.profile)
	if err != nil {
		return ""
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return ""
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWebMCPManifest+1))
	if err != nil || len(body) > maxWebMCPManifest {
		return ""
	}
	return string(body)
}

// parseWebMCPManifest validates and bounds a flat tool manifest. An invalid
// manifest is ignored (ok=false), never partially registered beyond the cap.
func parseWebMCPManifest(raw []byte) ([]DeclaredTool, bool) {
	if len(raw) == 0 || len(raw) > maxWebMCPManifest {
		return nil, false
	}
	var doc struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Invoke      string          `json:"invoke"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		// Accept a bare array as a convenience.
		var bare []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Invoke      string          `json:"invoke"`
		}
		if arrErr := json.Unmarshal(raw, &bare); arrErr != nil {
			return nil, false
		}
		doc.Tools = bare
	}
	if len(doc.Tools) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	out := make([]DeclaredTool, 0, min(len(doc.Tools), maxWebMCPTools))
	for _, item := range doc.Tools {
		if len(out) >= maxWebMCPTools {
			break
		}
		name := strings.TrimSpace(item.Name)
		if !validWebMCPName(name) || seen[strings.ToLower(name)] {
			continue
		}
		schema := item.InputSchema
		if len(schema) > maxWebMCPSchemaLen {
			continue
		}
		invoke := strings.TrimSpace(item.Invoke)
		if len(invoke) > 4000 {
			continue
		}
		seen[strings.ToLower(name)] = true
		desc := strings.TrimSpace(item.Description)
		if len(desc) > maxWebMCPDescription {
			desc = desc[:maxWebMCPDescription]
		}
		out = append(out, DeclaredTool{
			Name: name, Description: desc, InputSchema: schema, Invoke: invoke,
		})
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func validWebMCPName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}

// BestDeclaredTool picks the site-declared tool whose description best matches
// a goal, or nil when none is a clear match. browser_task prefers it; without
// a match the loop falls back to the ref-based accessibility snapshot.
func (p *Page) BestDeclaredTool(goal string) *DeclaredTool {
	tools := p.DiscoveredTools()
	if len(tools) == 0 {
		return nil
	}
	goalTokens := significantTokens(goal)
	if len(goalTokens) == 0 {
		return nil
	}
	bestScore := 0
	var best *DeclaredTool
	for i := range tools {
		tokens := significantTokens(tools[i].Name + " " + tools[i].Description)
		score := 0
		for _, gt := range goalTokens {
			for _, tt := range tokens {
				if gt == tt {
					score++
					break
				}
			}
		}
		if score > bestScore {
			bestScore = score
			best = &tools[i]
		}
	}
	if bestScore < 1 {
		return nil
	}
	return best
}

func significantTokens(text string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		if len(word) >= 3 && !webMCPStopWords[word] {
			out = append(out, word)
		}
	}
	return out
}

var webMCPStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "into": true, "your": true, "you": true, "are": true, "can": true,
}

// InvokeDeclaredTool calls a discovered site tool in the page's own scope with a
// bounded EvalBounded call, returning its JSON value.
func (p *Page) InvokeDeclaredTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RecoverValue(func() (json.RawMessage, error) {
		var tool *DeclaredTool
		for i := range p.discovered {
			if strings.EqualFold(p.discovered[i].Name, name) {
				tool = &p.discovered[i]
				break
			}
		}
		if tool == nil {
			return nil, fmt.Errorf("no WebMCP tool named %q is declared on this page", name)
		}
		tab, err := p.tabLocked()
		if err != nil {
			return nil, err
		}
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		encodedName, _ := json.Marshal(tool.Name)
		encodedInvoke, _ := json.Marshal(tool.Invoke)
		script := `(async () => {
			const name = ` + string(encodedName) + `;
			const invokeName = ` + string(encodedInvoke) + `;
			const args = ` + string(args) + `;
			if (typeof window.__webmcpInvoke === 'function') return await window.__webmcpInvoke(name, args);
			if (invokeName && typeof window[invokeName] === 'function') return await window[invokeName](args);
			const registry = window.__WEBMCP__ || (navigator && navigator.webmcp);
			if (registry && typeof registry.invoke === 'function') return await registry.invoke(name, args);
			throw new Error('WebMCP tool ' + name + ' has no invocable function');
		})()`
		value, err := p.engine.EvaluateJSON(ctx, tab, script)
		if err != nil {
			return nil, p.failed(ctx, err)
		}
		return value, nil
	})
}

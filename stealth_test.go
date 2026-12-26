package browser_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserSurfaceIsCoherentWithChromeUA(t *testing.T) {
	ctx := t.Context()
	page := newMountedPage(t, `<!doctype html><html><body><p id="probe">probe</p></body></html>`)
	raw, err := page.Evaluate(ctx, `JSON.stringify({
		ua: navigator.userAgent,
		webdriver: navigator.webdriver,
		chrome: typeof window.chrome,
		chromeRuntime: !!(window.chrome && window.chrome.runtime),
		plugins: navigator.plugins ? navigator.plugins.length : -1,
		pluginName: navigator.plugins && navigator.plugins[0] ? navigator.plugins[0].name : '',
		mimeTypes: navigator.mimeTypes ? navigator.mimeTypes.length : -1,
		languages: navigator.languages ? navigator.languages.length : -1,
		permissionsQuery: !!(navigator.permissions && typeof navigator.permissions.query === 'function'),
		platform: navigator.platform,
		vendor: navigator.vendor,
		brands: navigator.userAgentData && navigator.userAgentData.brands ? navigator.userAgentData.brands.length : -1
	})`)
	if err != nil {
		t.Fatal(err)
	}
	var probe struct {
		UA               string `json:"ua"`
		Webdriver        any    `json:"webdriver"`
		Chrome           string `json:"chrome"`
		ChromeRuntime    bool   `json:"chromeRuntime"`
		Plugins          int    `json:"plugins"`
		PluginName       string `json:"pluginName"`
		MimeTypes        int    `json:"mimeTypes"`
		Languages        int    `json:"languages"`
		PermissionsQuery bool   `json:"permissionsQuery"`
		Platform         string `json:"platform"`
		Vendor           string `json:"vendor"`
		Brands           int    `json:"brands"`
	}
	if err := json.Unmarshal([]byte(raw), &probe); err != nil {
		t.Fatalf("probe is not JSON: %v\n%s", err, raw)
	}
	if !strings.Contains(probe.UA, "Chrome/") {
		t.Fatalf("navigator.userAgent = %q, want the profile's Chrome UA", probe.UA)
	}
	if probe.Webdriver == true {
		t.Fatalf("navigator.webdriver is true; the automation tell must be false or absent")
	}
	if probe.Chrome != "object" || !probe.ChromeRuntime {
		t.Fatalf("window.chrome surface = %q runtime=%v, want a coherent Chrome object", probe.Chrome, probe.ChromeRuntime)
	}
	if probe.Plugins <= 0 || probe.MimeTypes <= 0 || probe.PluginName == "" {
		t.Fatalf("plugins/mimeTypes empty under a Chrome UA: plugins=%d (%q) mimeTypes=%d", probe.Plugins, probe.PluginName, probe.MimeTypes)
	}
	if probe.Languages <= 0 {
		t.Fatalf("navigator.languages is empty")
	}
	if !probe.PermissionsQuery {
		t.Fatalf("navigator.permissions.query is missing")
	}
	if probe.Vendor != "Google Inc." {
		t.Fatalf("navigator.vendor = %q, want Google Inc.", probe.Vendor)
	}
	if probe.Brands <= 0 {
		t.Fatalf("navigator.userAgentData.brands is empty under a Chrome UA")
	}
	wantPlatform := ""
	switch {
	case strings.Contains(probe.UA, "Windows NT"):
		wantPlatform = "Win32"
	case strings.Contains(probe.UA, "Mac OS X") || strings.Contains(probe.UA, "Macintosh"):
		wantPlatform = "MacIntel"
	case strings.Contains(probe.UA, "Linux"):
		wantPlatform = "Linux"
	}
	if wantPlatform != "" && !strings.Contains(probe.Platform, strings.TrimSuffix(wantPlatform, "32")) {
		t.Fatalf("navigator.platform = %q disagrees with UA %q", probe.Platform, probe.UA)
	}
	state, err := page.Evaluate(ctx, `navigator.permissions.query({name:'notifications'}).then(s => s.state)`)
	if err != nil {
		t.Fatalf("permissions.query: %v", err)
	}
	switch state {
	case "granted", "denied", "prompt", "default":
	default:
		t.Fatalf("permissions.query state = %q", state)
	}
}

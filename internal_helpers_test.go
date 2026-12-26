package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	browser "github.com/malivvan/browser/bindings"
)

func TestTruncateEvaluateText(t *testing.T) {
	if got := truncateEvaluateText("short", 100); got != "short" {
		t.Errorf("short text = %q", got)
	}
	got := truncateEvaluateText(strings.Repeat("a", 20), 10)
	if !strings.HasPrefix(got, "aaaaaaaaaa") || !strings.Contains(got, "truncated 10 bytes") {
		t.Errorf("ascii truncation = %q", got)
	}
	// Cutting in the middle of a multi-byte rune must retreat to a boundary.
	multi := strings.Repeat("é", 5) // 10 bytes, 2 bytes each
	got = truncateEvaluateText(multi, 5)
	if !strings.HasPrefix(got, "éé") || strings.HasPrefix(got, "ééé") || !strings.Contains(got, "truncated 6 bytes") {
		t.Errorf("rune boundary truncation = %q", got)
	}
}

func TestMarshalTruncatedJSON(t *testing.T) {
	raw := []byte(`"` + strings.Repeat("x", 5000) + `"`)
	encoded := marshalTruncatedJSON(raw)
	var decoded map[string]any
	if err := decodeJSONForTest(encoded, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded["truncated"] != true {
		t.Errorf("truncated = %v", decoded["truncated"])
	}
	if int(decoded["originalLength"].(float64)) != len(raw) {
		t.Errorf("originalLength = %v, want %d", decoded["originalLength"], len(raw))
	}
	preview, _ := decoded["preview"].(string)
	if len(preview) != 4096 || !strings.HasPrefix(preview, `"`) {
		t.Errorf("preview length = %d, prefix = %q", len(preview), preview[:min(4, len(preview))])
	}
	// Small input keeps its own first 4096 bytes as preview.
	small := []byte(`"hello"`)
	encoded = marshalTruncatedJSON(small)
	if !strings.Contains(string(encoded), `"truncated":true`) {
		t.Errorf("small encoded = %s", encoded)
	}
}

func TestBoundedEvaluateScriptWrappers(t *testing.T) {
	expr := `document.title`
	for _, asJSON := range []bool{false, true} {
		script := boundedEvaluateScript(expr, asJSON)
		if !strings.Contains(script, "("+expr+")") {
			t.Errorf("script missing expression (asJSON=%v): %s", asJSON, script)
		}
		if !strings.Contains(script, "await") || !strings.Contains(script, "truncated") {
			t.Errorf("script missing await/clip (asJSON=%v)", asJSON)
		}
		if !strings.Contains(script, "65536") {
			t.Errorf("script missing result cap (asJSON=%v)", asJSON)
		}
	}
}

func decodeJSONForTest(raw []byte, out any) error {
	return json.Unmarshal(raw, out)
}

func TestWebURLAndHeaders(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"https://example.test/path", true},
		{"http://127.0.0.1:8080/", true},
		{"ftp://example.test/", false},
		{"https://user:pass@example.test/", false},
		{"https:///path", false},
	}
	for _, tc := range cases {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := webURL(u); got != tc.want {
			t.Errorf("webURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
	if webURL(nil) {
		t.Error("nil URL should not be a web URL")
	}

	validNames := []string{"Content-Type", "x-custom", "a!#$%&'*+-.^_`|~9"}
	for _, name := range validNames {
		if !validHeaderName(name) {
			t.Errorf("validHeaderName(%q) = false", name)
		}
	}
	for _, name := range []string{"", "bad name", "line\r\nbreak", "semi;colon"} {
		if validHeaderName(name) {
			t.Errorf("validHeaderName(%q) = true", name)
		}
	}
	if !validHeaderValue("plain value\twith tab") {
		t.Error("tab should be a valid header value")
	}
	for _, value := range []string{"bad\x00", "bad\x7f", "line\nbreak"} {
		if validHeaderValue(value) {
			t.Errorf("validHeaderValue(%q) = true", value)
		}
	}
}

func TestResponseBodyAlreadyDecoded(t *testing.T) {
	gzipBody := []byte{0x1f, 0x8b, 0x08, 0x00}
	plain := []byte("hello world")
	cases := []struct {
		name   string
		header http.Header
		body   []byte
		want   bool
	}{
		{"no encoding", http.Header{}, plain, false},
		{"gzip header and gzip body", http.Header{"Content-Encoding": {"gzip"}}, gzipBody, false},
		{"gzip header and plain body", http.Header{"Content-Encoding": {"gzip"}}, plain, true},
		{"x-gzip header and plain body", http.Header{"Content-Encoding": {"x-gzip"}}, plain, true},
		{"empty body with encoding", http.Header{"Content-Encoding": {"gzip"}}, nil, true},
		{"empty coding list", http.Header{"Content-Encoding": {" , "}}, plain, true},
		{"multiple codings", http.Header{"Content-Encoding": {"gzip, br"}}, plain, false},
		{"brotli coding", http.Header{"Content-Encoding": {"br"}}, plain, false},
		{"single byte gzip", http.Header{"Content-Encoding": {"gzip"}}, []byte{0x1f}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := responseBodyAlreadyDecoded(tc.header, tc.body); got != tc.want {
				t.Errorf("responseBodyAlreadyDecoded = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRetryableAndErrorLabelHelpers(t *testing.T) {
	for _, method := range []string{"GET", "get", " HEAD "} {
		if !retryableFetchMethod(method) {
			t.Errorf("retryableFetchMethod(%q) = false", method)
		}
	}
	for _, method := range []string{"POST", "PUT", "DELETE", ""} {
		if retryableFetchMethod(method) {
			t.Errorf("retryableFetchMethod(%q) = true", method)
		}
	}
	for _, e := range []browser.FetchError{browser.FetchErrorDNS, browser.FetchErrorConnect, browser.FetchErrorTLS} {
		if !retryableFetchError(e) {
			t.Errorf("retryableFetchError(%v) = false", e)
		}
	}
	for _, e := range []browser.FetchError{browser.FetchErrorTimeout, browser.FetchErrorLimit} {
		if retryableFetchError(e) {
			t.Errorf("retryableFetchError(%v) = true", e)
		}
	}
	labels := map[browser.FetchError]string{
		browser.FetchErrorDNS:       "dns",
		browser.FetchErrorConnect:   "connect",
		browser.FetchErrorTLS:       "tls",
		browser.FetchErrorTimeout:   "timeout",
		browser.FetchErrorLimit:     "limit",
		browser.FetchErrorQueueFull: "queue-full",
		browser.FetchErrorCancelled: "cancelled",
	}
	for e, want := range labels {
		if got := fetchErrorLabel(e); got != want {
			t.Errorf("fetchErrorLabel(%v) = %q, want %q", e, got, want)
		}
	}
	if got := fetchErrorLabel(browser.FetchError(999)); got != "error" {
		t.Errorf("unknown label = %q", got)
	}
}

func TestFetchDebugSink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fetch.log")
	t.Setenv("EIDOS_BROWSER_FETCH_DEBUG", path)
	defer func() {
		fetchDebugSink = nil
		fetchDebugOnce = sync.Once{}
	}()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	dbg := fetchDebug()
	if dbg == nil {
		t.Fatal("fetchDebug returned nil with env set")
	}
	_ = dbg.Close()
	// Without the env knob it stays a no-op.
	t.Setenv("EIDOS_BROWSER_FETCH_DEBUG", "")
	if fetchDebug() != nil {
		t.Error("fetchDebug should be nil when env is unset")
	}
}

func TestCheckURLPolicyAndAllowlist(t *testing.T) {
	mustURL := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	cases := []struct {
		name  string
		url   *url.URL
		hosts []string
		ok    bool
	}{
		{"nil", nil, nil, false},
		{"ftp", mustURL("ftp://example.test/x"), nil, false},
		{"credentials", mustURL("https://u:p@example.test/"), nil, false},
		{"no host", mustURL("https:///path"), nil, false},
		{"https public", mustURL("https://example.test/"), nil, true},
		{"http public", mustURL("http://example.test/"), nil, false},
		{"http localhost", mustURL("http://localhost:8080/"), nil, true},
		{"http loopback IP", mustURL("http://127.0.0.1:8080/"), nil, true},
		{"https private IP", mustURL("https://10.0.0.5/"), nil, false},
		{"https link-local", mustURL("https://169.254.1.1/"), nil, false},
		{"allowlist match", mustURL("https://example.test/"), []string{"example.test"}, true},
		{"allowlist normalized", mustURL("https://EXAMPLE.test./"), []string{"example.test"}, true},
		{"allowlist wildcard", mustURL("https://api.example.test/"), []string{"*.example.test"}, true},
		{"allowlist wildcard base", mustURL("https://example.test/"), []string{"*.example.test"}, false},
		{"allowlist miss", mustURL("https://other.test/"), []string{"example.test"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckURLPolicy(tc.url, tc.hosts)
			if (err == nil) != tc.ok {
				t.Errorf("CheckURLPolicy error = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestHostNormalizationHelpers(t *testing.T) {
	if got := normalizeHosts([]string{" Example.COM ", "", "api.test."}); strings.Join(got, ",") != "example.com,api.test" {
		t.Errorf("normalizeHosts = %v", got)
	}
	if got := normalizeHostname(" [::1] "); got != "::1" {
		t.Errorf("normalizeHostname = %q", got)
	}
	if !isLoopbackHostname("localhost") || !isLoopbackHostname("127.0.0.1") || !isLoopbackHostname("::1") {
		t.Error("loopback hostnames should be recognized")
	}
	if isLoopbackHostname("example.test") {
		t.Error("example.test is not loopback")
	}
	if got := hostnameOf(" https://Example.test:8443/path "); got != "example.test" {
		t.Errorf("hostnameOf = %q", got)
	}
	if got := hostnameOf("://bad"); got != "" {
		t.Errorf("hostnameOf bad = %q", got)
	}
	if !hostInAllowlist([]string{"example.test"}, "EXAMPLE.test.") {
		t.Error("allowlist should normalize case and trailing dot")
	}
	if hostInAllowlist(nil, "example.test") {
		t.Error("empty allowlist should not match")
	}

	blocked := map[string]bool{
		"":            true,
		"10.0.0.1":    true,
		"192.168.1.1": true,
		"172.16.0.1":  true,
		"169.254.1.1": true,
		"224.0.0.1":   true,
		"0.0.0.0":     true,
		"127.0.0.1":   false,
		"::1":         false,
		"8.8.8.8":     false,
	}
	for raw, want := range blocked {
		var ip = net.ParseIP(raw)
		if got := BlockedIP(ip); got != want {
			t.Errorf("BlockedIP(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestProfileHelpers(t *testing.T) {
	cases := map[string]int{
		"chrome_154":   154,
		"Chrome_133":   133,
		"chrome_999":   999,
		"firefox_148":  -1,
		"":             -1,
		"chrome_abc":   0,
		"chrome_99_0":  99,
		"chrome_":      0,
		"safari_ios_1": -1,
	}
	for key, want := range cases {
		if got := chromeVersion(key); got != want {
			t.Errorf("chromeVersion(%q) = %d, want %d", key, got, want)
		}
	}
	names := ProfileNames()
	if len(names) == 0 {
		t.Fatal("ProfileNames is empty")
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Errorf("duplicate profile %q", name)
		}
		seen[name] = true
	}
	options := ProfileOptions()
	if len(options) == 0 || options[0] != "latest" {
		t.Errorf("ProfileOptions = %v", options)
	}
	optionSeen := map[string]bool{}
	for _, option := range options {
		if optionSeen[option] {
			t.Errorf("duplicate profile option %q", option)
		}
		optionSeen[option] = true
	}
	if ua := profileUserAgentFor("chrome_154"); ua == "" {
		t.Error("profileUserAgentFor returned empty UA")
	}
	if ua := profileUserAgentFor("not_a_profile"); ua != "" {
		t.Errorf("unknown profile UA = %q, want empty", ua)
	}
	if family, version := profileFamilyVersion("firefox_148"); family != "firefox" || version != 148 {
		t.Errorf("profileFamilyVersion = %q %d", family, version)
	}
	if family, _ := profileFamilyVersion("chrome_154"); family != "chrome" {
		t.Errorf("chrome family = %q", family)
	}
	_ = stealthProfileFor("chrome_154")
	_ = stealthProfileFor("firefox_148")
	_ = stealthProfileFor("unknown")
}

func TestRecoverHelpers(t *testing.T) {
	if recoverPanic(nil) != nil {
		t.Error("recoverPanic(nil) should be nil")
	}
	if err := recoverPanic("boom"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("recoverPanic = %v", err)
	}
	for _, message := range []string{
		"wasm error: x", "wasm trap", "wasm `unreachable`", "unreachable instruction executed",
		"out of bounds memory access", "tinybrowser:browser/engine@0.9.0",
	} {
		if !isEngineTrap(errors.New(message)) {
			t.Errorf("isEngineTrap(%q) = false", message)
		}
	}
	if isEngineTrap(nil) || isEngineTrap(errors.New("ordinary error")) {
		t.Error("ordinary errors must not be engine traps")
	}
	for _, name := range []string{"browser_navigate", "browser_snapshot", "browser_extract", "browser_screenshot", "browser_find", "browser_wait", "browser_wait_for"} {
		if !RetryableBrowserTool(name) {
			t.Errorf("RetryableBrowserTool(%q) = false", name)
		}
	}
	for _, name := range []string{"browser_click", "browser_type", "browser_fill", "browser_select", ""} {
		if RetryableBrowserTool(name) {
			t.Errorf("RetryableBrowserTool(%q) = true", name)
		}
	}
}

func TestSelectorHelpers(t *testing.T) {
	if err := ValidateSelector(""); err == nil {
		t.Error("empty selector should fail")
	}
	if err := ValidateSelector("div["); err == nil {
		t.Error("invalid selector should fail")
	}
	if err := ValidateSelector("main .card > a"); err != nil {
		t.Errorf("valid selector rejected: %v", err)
	}
	count, err := CascadiaMatchCount(`<div class="a"><p>1</p><p>2</p></div>`, "p")
	if err != nil || count != 2 {
		t.Errorf("CascadiaMatchCount = %d, %v", count, err)
	}
	if _, err := CascadiaMatchCount(`<p></p>`, "p["); err == nil {
		t.Error("invalid selector should error")
	}
	summary := FindSummary(nil, "#missing")
	if !strings.Contains(summary, "no elements match") {
		t.Errorf("empty summary = %q", summary)
	}
	summary = FindSummary([]Match{{Ref: "e1", Role: "button", Name: "Go"}, {Ref: "e2", Role: "link", Hint: "body > a"}}, "a")
	for _, want := range []string{"e1", "button", `"Go"`, "e2", "path=body > a"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary missing %q:\n%s", want, summary)
		}
	}
}

func TestContextOwnerHelpers(t *testing.T) {
	if got := CompanionOwner(); got != Owner("companion") {
		t.Errorf("CompanionOwner = %q", got)
	}
	if got := AgentOwner("  ref-1 "); got != Owner("agent:ref-1") {
		t.Errorf("AgentOwner = %q", got)
	}
	ctx := WithOwner(context.Background(), "  ")
	if got := OwnerFromContext(ctx); got != CompanionOwner() {
		t.Errorf("blank owner = %q", got)
	}
	ctx = WithOwner(context.Background(), "agent:x")
	if got := OwnerFromContext(ctx); got != Owner("agent:x") {
		t.Errorf("owner from context = %q", got)
	}
	if got := OwnerFromContext(context.Background()); got != CompanionOwner() {
		t.Errorf("default owner = %q", got)
	}
	if got := OwnerFromContext(nil); got != CompanionOwner() {
		t.Errorf("nil context owner = %q", got)
	}
}

func TestNilManagerAndManagerAccessors(t *testing.T) {
	var nilManager *Manager
	if nilManager.CaptchaConfig() != (CaptchaConfig{}) {
		t.Error("nil manager CaptchaConfig")
	}
	if nilManager.Hosts() != nil || nilManager.Profile() != "" || nilManager.Profiles("owner") != nil || nilManager.Seeds("owner") != nil {
		t.Error("nil manager accessors should return zero values")
	}
	if err := nilManager.Close(context.Background()); err != nil {
		t.Errorf("nil manager Close = %v", err)
	}
	if err := nilManager.Inherit(context.Background(), "a", "b"); err != nil {
		t.Errorf("nil manager Inherit = %v", err)
	}
	if _, err := nilManager.Page(context.Background(), "owner"); err == nil {
		t.Error("nil manager Page should fail")
	}
	if _, err := nilManager.PageForProfile(context.Background(), "owner", "latest"); err == nil {
		t.Error("nil manager PageForProfile should fail")
	}

	m := NewManager(TransportConfig{Profile: "latest"}, []string{"Example.test", ""}, CaptchaConfig{APIKey: "k"})
	if m.CaptchaConfig().APIKey != "k" {
		t.Errorf("CaptchaConfig = %+v", m.CaptchaConfig())
	}
	if hosts := m.Hosts(); len(hosts) != 1 || hosts[0] != "example.test" {
		t.Errorf("Hosts = %v", hosts)
	}
	hosts := m.Hosts()
	hosts[0] = "mutated"
	if m.Hosts()[0] != "example.test" {
		t.Error("Hosts should return a copy")
	}
	if m.Profile() != "latest" {
		t.Errorf("Profile = %q", m.Profile())
	}
	if got := boundText("hello", 10); got != "hello" {
		t.Errorf("boundText short = %q", got)
	}
	if got := boundText("hello world", 5); got != "hello…" {
		t.Errorf("boundText long = %q", got)
	}
	if err := m.Close(context.Background()); err != nil {
		t.Errorf("empty manager Close = %v", err)
	}
}

func TestPageFetchHelpers(t *testing.T) {
	// Offline fetch records the refused host once and queues nothing.
	offline := &pageFetch{}
	ok, err := offline.StartFetch(context.Background(), browser.FetchRequest{ID: 1, Owner: 1, URL: "https://Example.test/a"})
	if err != nil || ok {
		t.Fatalf("offline StartFetch = %v, %v", ok, err)
	}
	if refused := offline.refused; len(refused) != 1 || refused[0] != "Example.test" {
		t.Errorf("refused = %v", refused)
	}
	for i := 0; i < 100; i++ {
		offline.refuse("example.test")
		offline.refuse("host-" + strings.Repeat("x", 1) + string(rune('a'+i%26)))
	}
	if len(offline.refused) > 64 {
		t.Errorf("refused list not bounded: %d", len(offline.refused))
	}

	// Queued fetch limit and duplicate ids.
	f := &pageFetch{anyHost: true}
	for i := uint64(0); i < 257; i++ {
		ok, err := f.StartFetch(context.Background(), browser.FetchRequest{ID: i, Owner: 1, URL: "https://example.test/"})
		if err != nil {
			t.Fatal(err)
		}
		if !ok && i < 256 {
			t.Fatalf("fetch %d refused early", i)
		}
	}
	// Cancel a queued fetch and ensure pop skips it.
	if err := f.CancelFetch(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	req, ok := f.pop(1)
	if !ok || req.ID == 5 {
		t.Fatalf("pop returned cancelled fetch: %+v, %v", req, ok)
	}
	if f.finish(req.ID) != true {
		t.Error("finish active fetch should succeed once")
	}
	if f.finish(req.ID) {
		t.Error("finish should not succeed twice")
	}
	if f.finish(9999) {
		t.Error("finish unknown id should fail")
	}
	if err := f.CancelFetch(context.Background(), req.ID); err != nil {
		t.Fatal(err)
	}

	// UserPrompt defaults to dismissed, and uses a custom handler when set.
	outcome, err := f.UserPrompt(context.Background(), 1, browser.PromptKindAlert, "hello", nil)
	if err != nil || outcome.Case != browser.PromptOutcomeCaseDismissed {
		t.Errorf("default prompt = %+v, %v", outcome, err)
	}
	answer := new(string)
	f.prompt = func(_ context.Context, _ uint64, _ browser.PromptKind, message string, value *string) (browser.PromptOutcome, error) {
		if message != "msg" {
			t.Errorf("prompt message = %q", message)
		}
		if value != nil {
			*value = "answer"
		}
		return browser.PromptOutcomeAccepted(value), nil
	}
	outcome, err = f.UserPrompt(context.Background(), 1, browser.PromptKindPrompt, "msg", answer)
	if v, ok := outcome.Accepted(); err != nil || !ok || v == nil || *v != "answer" {
		t.Errorf("custom prompt = %+v, %v", outcome, err)
	}
}

func TestNilSessionNetworkLogAndPromptHandler(t *testing.T) {
	var nilSession *Session
	if got := nilSession.NetworkLog(); got != nil {
		t.Errorf("nil session NetworkLog = %v", got)
	}
	s := &Session{host: &pageFetch{}}
	s.SetPromptHandler(func(context.Context, uint64, browser.PromptKind, string, *string) (browser.PromptOutcome, error) {
		return browser.PromptOutcomeDismissed(), nil
	})
	if s.host.prompt == nil {
		t.Error("SetPromptHandler did not store the handler")
	}
	if got := s.NetworkLog(); got != nil {
		t.Errorf("empty session NetworkLog = %v", got)
	}
	if got := s.Refused(); got != nil {
		t.Errorf("empty Refused = %v", got)
	}
}

func TestCropCaptchaPNG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 320, 180))
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	cropped, err := cropCaptchaPNG(buf.Bytes(), 100, 100, 200, 200)
	if err != nil {
		t.Fatalf("crop: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(cropped))
	if err != nil {
		t.Fatal(err)
	}
	// 320/1280 = 0.25 scale: 200x200 viewport region -> 50x50.
	if cfg.Width != 50 || cfg.Height != 50 {
		t.Errorf("cropped size = %dx%d, want 50x50", cfg.Width, cfg.Height)
	}
	if _, err := cropCaptchaPNG(buf.Bytes(), 5000, 5000, 10, 10); err == nil {
		t.Error("outside-viewport crop should fail")
	}
	if _, err := cropCaptchaPNG([]byte("not png"), 0, 0, 10, 10); err == nil {
		t.Error("invalid PNG should fail")
	}
}

func TestDecodeImageDataURL(t *testing.T) {
	decoded, mime, ok := decodeImageDataURL("data:image/jpeg;base64,aGVsbG8=")
	if !ok || mime != "image/jpeg" || string(decoded) != "hello" {
		t.Errorf("decode = %q %q %v", decoded, mime, ok)
	}
	if _, mime, ok := decodeImageDataURL("data:image/png;charset=utf8;base64,aGVsbG8="); !ok || mime != "image/png" {
		t.Errorf("charset mime = %q %v", mime, ok)
	}
	if _, mime, ok := decodeImageDataURL("data:image/png,aGVsbG8="); ok || mime != "" {
		t.Errorf("non-base64 data URL = %q %v, want rejected", mime, ok)
	}
	if _, _, ok := decodeImageDataURL("data:image/png;base64,!!!"); ok {
		t.Error("invalid base64 should fail")
	}
	if _, _, ok := decodeImageDataURL("not-a-data-url"); ok {
		t.Error("missing comma should fail")
	}
}

func TestRenderRejectsInvalidDimensions(t *testing.T) {
	for _, dims := range [][2]uint32{{0, 10}, {10, 0}, {5000, 5000}} {
		if _, err := RenderHTML(context.Background(), "<p>x</p>", dims[0], dims[1]); err == nil {
			t.Errorf("RenderHTML(%d,%d) should fail", dims[0], dims[1])
		}
	}
}

func TestStealthCoherenceScript(t *testing.T) {
	script := coherenceInitScript("Mozilla/5.0 Chrome/154.0.0.0 Safari/537.36")
	if !strings.Contains(script, "Mozilla/5.0 Chrome/154.0.0.0") || !strings.Contains(script, "webdriver") {
		t.Error("coherence script missing UA or webdriver patch")
	}
	empty := coherenceInitScript("")
	if !strings.Contains(empty, `""`) {
		t.Error("empty UA should be quoted")
	}
	if !isLoopbackHostname("localhost") {
		t.Error("sanity check")
	}
}

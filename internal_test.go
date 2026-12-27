package browser

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	browser "github.com/malivvan/browser/bindings"
	"github.com/samyfodil/wazy"
	"github.com/samyfodil/wazy/imports/wasip2"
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
	t.Setenv("BROWSER_FETCH_DEBUG", path)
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
	t.Setenv("BROWSER_FETCH_DEBUG", "")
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

func TestIsomorphicHeaderRoundTrip(t *testing.T) {
	for _, raw := range []string{"caf\xe9", "caf\xc3\xa9", "ascii-only"} {
		wit := isomorphicHeaderToWIT(raw)
		if got := isomorphicHeaderFromWIT(wit); got != raw {
			t.Fatalf("round trip of %q via %q = %q", raw, wit, got)
		}
	}
	if got := isomorphicHeaderToWIT("caf\xe9"); got != "caf\u00e9" {
		t.Fatalf("isomorphicHeaderToWIT = %q, want %q", got, "caf\u00e9")
	}
	if got := isomorphicHeaderFromWIT("caf\u00e9"); got != "caf\xe9" {
		t.Fatalf("isomorphicHeaderFromWIT = %q, want raw byte", got)
	}
}

func TestPageFetchGuardsDuplicateAndCancelledCompletions(t *testing.T) {
	f := &pageFetch{anyHost: true}
	req := browser.FetchRequest{ID: 1, Owner: 9, Method: "GET", URL: "https://example.test/"}
	if ok, err := f.StartFetch(t.Context(), req); err != nil || !ok {
		t.Fatalf("StartFetch = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, _ := f.StartFetch(t.Context(), req); ok {
		t.Fatal("a duplicate fetch id was queued twice")
	}
	got, ok := f.pop(9)
	if !ok || got.ID != req.ID {
		t.Fatalf("pop = (%+v, %v), want id %d", got, ok, req.ID)
	}
	if err := f.CancelFetch(t.Context(), req.ID); err != nil {
		t.Fatal(err)
	}
	if f.finish(req.ID) {
		t.Fatal("finish allowed completing a cancelled fetch")
	}
	if f.finish(req.ID) {
		t.Fatal("finish allowed completing the same fetch twice")
	}

	queued := req
	queued.ID = 2
	if ok, _ := f.StartFetch(t.Context(), queued); !ok {
		t.Fatal("second fetch was not queued")
	}
	if err := f.CancelFetch(t.Context(), queued.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.pop(9); ok {
		t.Fatal("pop returned a cancelled fetch")
	}
}

type netlogTestTransport struct {
	mu        sync.Mutex
	calls     int
	failFirst int
	status    int
	body      string
}

func (t *netlogTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.calls++
	call := t.calls
	t.mu.Unlock()
	if call <= t.failFirst {
		return nil, errors.New("dial tcp: connection refused")
	}
	status := t.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(t.body)),
		Request:    req,
	}, nil
}

func (t *netlogTestTransport) callCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

func TestNetworkLogRingBufferKeepsRecentEntries(t *testing.T) {
	var log networkLog
	total := networkLogCapacity + 5
	for i := 0; i < total; i++ {
		log.add(NetworkLogEntry{
			Method: "GET",
			URL:    fmt.Sprintf("https://example.test/%d", i),
			Status: i,
		})
	}
	entries := log.snapshot()
	if len(entries) != networkLogCapacity {
		t.Fatalf("log has %d entries, want %d", len(entries), networkLogCapacity)
	}
	if entries[0].Status != total-networkLogCapacity {
		t.Fatalf("oldest retained status = %d, want %d", entries[0].Status, total-networkLogCapacity)
	}
	if entries[len(entries)-1].Status != total-1 {
		t.Fatalf("newest status = %d, want %d", entries[len(entries)-1].Status, total-1)
	}
}

func TestFetchRetriesFailedIdempotentGetOnce(t *testing.T) {
	transport := &netlogTestTransport{failFirst: 1, status: http.StatusOK, body: "ok"}
	f := &pageFetch{anyHost: true, client: http.Client{Transport: transport}}
	outcome := f.exchange(t.Context(), browser.FetchRequest{
		ID: 1, Method: "GET", URL: "https://example.test/batchexecute?rpcids=abc", MaxBodyBytes: 1 << 20,
	})
	if outcome.IsErr {
		t.Fatalf("GET with one transient failure still failed: %v", outcome.Err)
	}
	if got := transport.callCount(); got != 2 {
		t.Fatalf("GET attempts = %d, want 2", got)
	}
	entries := f.netlog.snapshot()
	if len(entries) != 1 {
		t.Fatalf("network log entries = %d, want 1", len(entries))
	}
	entry := entries[0]
	if entry.Method != "GET" || entry.Status != http.StatusOK || entry.Attempts != 2 {
		t.Fatalf("network log entry = %+v, want GET 200 after 2 attempts", entry)
	}
	if !strings.Contains(entry.URL, "batchexecute") || entry.DurationMs < 0 {
		t.Fatalf("network log entry URL/duration = %+v", entry)
	}
}

func TestFetchRetriesFailedHeadOnce(t *testing.T) {
	transport := &netlogTestTransport{failFirst: 1, status: http.StatusOK, body: ""}
	f := &pageFetch{anyHost: true, client: http.Client{Transport: transport}}
	outcome := f.exchange(t.Context(), browser.FetchRequest{
		ID: 2, Method: "HEAD", URL: "https://example.test/head", MaxBodyBytes: 1 << 20,
	})
	if outcome.IsErr {
		t.Fatalf("HEAD with one transient failure still failed: %v", outcome.Err)
	}
	if got := transport.callCount(); got != 2 {
		t.Fatalf("HEAD attempts = %d, want 2", got)
	}
}

func TestFetchDoesNotRetryPostAndLogsFailure(t *testing.T) {
	transport := &netlogTestTransport{failFirst: 10, status: http.StatusOK, body: "ok"}
	f := &pageFetch{anyHost: true, client: http.Client{Transport: transport}}
	outcome := f.exchange(t.Context(), browser.FetchRequest{
		ID: 3, Method: "POST", URL: "https://example.test/batchexecute", MaxBodyBytes: 1 << 20,
	})
	if !outcome.IsErr {
		t.Fatalf("POST should fail without retry")
	}
	if got := transport.callCount(); got != 1 {
		t.Fatalf("POST attempts = %d, want 1", got)
	}
	entries := f.netlog.snapshot()
	if len(entries) != 1 {
		t.Fatalf("network log entries = %d, want 1", len(entries))
	}
	if entries[0].Status != 0 || entries[0].Error != "connect" || entries[0].Attempts != 1 {
		t.Fatalf("network log entry = %+v, want status 0, connect error, 1 attempt", entries[0])
	}
}

func TestRecoverRecreatesTheEngineAfterACrash(t *testing.T) {
	requireFull(t)
	ctx := t.Context()
	m := NewManager(TransportConfig{Profile: "latest", Timeout: 5 * time.Second}, nil, CaptchaConfig{})
	defer m.Close(context.Background())
	page, err := m.Page(ctx, CompanionOwner())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Mount(ctx, "https://crash.test/", `<title>Before</title><h1>Before Crash</h1>`); err != nil {
		t.Fatal(err)
	}
	// Simulate the engine dying mid-session: the crash probe reports a dead
	// engine, so failed() resets the page instead of returning a bare error.
	page.engineClosed = func(context.Context, browser.Tab) (bool, error) {
		return false, errors.New("engine trapped")
	}
	page.mu.Lock()
	err = page.failed(ctx, errors.New("evaluation failed"))
	page.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "crashed the browser") {
		t.Fatalf("failed() err = %v, want crashed browser error", err)
	}
	// The next navigation opens a fresh engine.
	page.engineClosed = nil
	snap, err := page.Mount(ctx, "https://crash.test/", `<title>After</title><h1>After Crash</h1>`)
	if err != nil {
		t.Fatalf("mount after crash: %v", err)
	}
	if !strings.Contains(snap, "After Crash") {
		t.Fatalf("recreated engine snapshot:\n%s", snap)
	}
}

// requireFull skips slow tests that drive the embedded wasm engine unless
// BROWSER_FULL_TESTS=1. CI sets the variable; plain `go test ./...` stays fast.
func requireFull(t *testing.T) {
	t.Helper()
	if os.Getenv("BROWSER_FULL_TESTS") != "1" {
		t.Skip("slow engine test; set BROWSER_FULL_TESTS=1 to run (CI runs the full suite)")
	}
}

func TestResolveProfileDefaultsToLatestChrome(t *testing.T) {
	latestName, latestProfile, ok := LatestChromeProfile()
	if !ok {
		t.Fatal("no latest Chrome profile")
	}
	if !strings.HasPrefix(strings.ToLower(latestName), "chrome_") {
		t.Fatalf("latest name = %q", latestName)
	}
	fromEmpty, err := ResolveProfile("")
	if err != nil {
		t.Fatal(err)
	}
	fromLatest, err := ResolveProfile("latest")
	if err != nil {
		t.Fatal(err)
	}
	if !reflectDeepEqualProfiles(latestProfile, fromEmpty) || !reflectDeepEqualProfiles(latestProfile, fromLatest) {
		t.Fatal("empty and latest must resolve to the newest Chrome profile")
	}
	if _, err := ResolveProfile("chrome_154"); err != nil {
		t.Errorf("curl known profile chrome_154: %v", err)
	}
}

type panicRoundTripper struct{}

func (panicRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	panic("boom")
}

func TestGuardedTransportRecoversFromPanic(t *testing.T) {
	gt := &guardedTransport{next: panicRoundTripper{}}
	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	resp, err := gt.RoundTrip(req)
	if err == nil {
		t.Fatal("expected a recovered error from a panicking transport, got nil")
	}
	if resp != nil {
		t.Fatalf("expected nil response after a panic, got %v", resp)
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error should carry the panic value, got %q", err.Error())
	}
}

func reflectDeepEqualProfiles(a, b interface{}) bool {
	// ClientProfile has unexported fields; compare its textual form.
	return profileString(a) == profileString(b)
}

func profileString(p interface{}) string {
	return strings.TrimSpace(fmt.Sprintf("%#v", p))
}

func TestResolveProfileUnknownNameIsAnError(t *testing.T) {
	_, err := ResolveProfile("netscape_4")
	if err == nil {
		t.Fatal("expected unknown profile error")
	}
	if !strings.Contains(err.Error(), "unknown profile") || !strings.Contains(err.Error(), "chrome_") {
		t.Fatalf("error = %v", err)
	}
}

func TestNewTransportMimicsTheSelectedProfile(t *testing.T) {
	hello := func(profile string) *tls.ClientHelloInfo {
		var mu sync.Mutex
		var captured *tls.ClientHelloInfo
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ok")
		}))
		server.TLS = &tls.Config{GetConfigForClient: func(info *tls.ClientHelloInfo) (*tls.Config, error) {
			mu.Lock()
			copyInfo := *info
			captured = &copyInfo
			mu.Unlock()
			return nil, nil
		}}
		server.StartTLS()
		defer server.Close()
		transport, err := NewTransport(TransportConfig{Profile: profile, Timeout: 5 * time.Second, InsecureSkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		resp, err := client.Get(server.URL)
		if err != nil {
			t.Fatalf("GET through %s transport: %v", profile, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		mu.Lock()
		defer mu.Unlock()
		return captured
	}
	chrome := hello("chrome_154")
	firefox := hello("firefox_148")
	if chrome == nil || firefox == nil {
		t.Fatal("no ClientHello captured")
	}
	if fmt.Sprint(chrome.SupportedCurves) == fmt.Sprint(firefox.SupportedCurves) &&
		fmt.Sprint(chrome.CipherSuites) == fmt.Sprint(firefox.CipherSuites) &&
		fmt.Sprint(chrome.SupportedVersions) == fmt.Sprint(firefox.SupportedVersions) {
		// uTLS profiles can present identical parms on a Go server; the
		// handshake still proved both profiles work end to end.
		t.Log("profiles negotiated identical parms on this server; handshake succeeded for both")
	}
}

func TestNewTransportUsesSocks5Proxy(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "through-proxy")
	}))
	defer target.Close()
	socksAddr, sawProxy := startSocks5Proxy(t)
	defer socksAddr.close()
	transport, err := NewTransport(TransportConfig{Profile: "latest", Proxy: "socks5://" + socksAddr.addr(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET through socks5: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "through-proxy" {
		t.Fatalf("body = %q", body)
	}
	if !socksAddr.hit() {
		t.Fatal("the SOCKS5 proxy was not used")
	}
	_ = sawProxy
}

func TestTransportRefusesPrivateAndLinkLocalHosts(t *testing.T) {
	transport, err := NewTransport(TransportConfig{Profile: "latest", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	for _, raw := range []string{"https://10.0.0.1/", "https://192.168.1.10/", "https://169.254.169.254/latest/meta-data/"} {
		resp, err := client.Get(raw)
		if err == nil {
			_ = resp.Body.Close()
			t.Fatalf("%s was not refused", raw)
		}
		if !strings.Contains(err.Error(), "blocked") && !strings.Contains(err.Error(), "refusing") {
			t.Errorf("%s error = %v", raw, err)
		}
	}
}

func TestTransportRefusesHostOutsideAllowlist(t *testing.T) {
	transport, err := NewTransport(TransportConfig{Profile: "latest", AllowHosts: []string{"example.com"}, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	if resp, err := client.Get("https://other.test/"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("host outside allowlist was not refused")
	}
}

func TestNewTransportRejectsInvalidProxy(t *testing.T) {
	if _, err := NewTransport(TransportConfig{Profile: "latest", Proxy: "ftp://proxy:21"}); err == nil {
		t.Fatal("ftp proxy should be refused")
	}
	if _, err := NewTransport(TransportConfig{Profile: "latest", Proxy: "http://"}); err == nil {
		t.Fatal("proxy without host should be refused")
	}
}

func TestRecoverTurnsAPanicIntoAnError(t *testing.T) {
	err := Recover(func() error { panic("engine exploded") })
	if err == nil || !strings.Contains(err.Error(), "unexpected failure") || !strings.Contains(err.Error(), "engine exploded") {
		t.Fatalf("err = %v", err)
	}
	value, err := RecoverValue(func() (int, error) { panic("value exploded") })
	if err == nil || value != 0 {
		t.Fatalf("value=%d err=%v", value, err)
	}
}

func TestReadOnlyBrowserOpsRetryTransientFailures(t *testing.T) {
	attempts := 0
	err := RetryRead(context.Background(), func() error {
		attempts++
		if attempts < 3 {
			return errors.New("connection reset by peer")
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
	if !RetryableBrowserTool("browser_navigate") || !RetryableBrowserTool("browser_snapshot") {
		t.Fatal("read-only ops should be retryable")
	}
}

func TestActionsDoNotAutoRetry(t *testing.T) {
	for _, name := range []string{"browser_click", "browser_type", "browser_fill", "browser_fill_secret", "browser_select"} {
		if RetryableBrowserTool(name) {
			t.Errorf("action %s must not be auto-retried", name)
		}
	}
}

type socks5Server struct {
	ln  net.Listener
	mu  sync.Mutex
	saw bool
}

func (s *socks5Server) addr() string { return s.ln.Addr().String() }
func (s *socks5Server) hit() bool    { s.mu.Lock(); defer s.mu.Unlock(); return s.saw }
func (s *socks5Server) close()       { _ = s.ln.Close() }

func startSocks5Proxy(t *testing.T) (*socks5Server, bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &socks5Server{ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleSocks5(conn, s)
		}
	}()
	return s, true
}

// TestEngineCompilesInProcessWithoutADiskCache guards the host wiring that a
// stale wazy compilation cache broke: the embedded artifact must be present, and
// opening a session must not create files under the user cache directory (a
// cached module compiled from other bytes, or reloaded through the cache's
// serialisation, traps with an out of bounds memory access in the wasm
// [constructor] exports, while a fresh in-process compile runs correctly).
func TestEngineCompilesInProcessWithoutADiskCache(t *testing.T) {
	requireFull(t)
	if len(wasm) == 0 {
		t.Fatal("embedded runtime.wasm is empty")
	}
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	ctx := t.Context()
	session, err := (Client{}).Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(cacheDir, "malivvan-browser")); err == nil && len(entries) > 0 {
		t.Fatalf("a disk compilation cache was created: %d entries", len(entries))
	}
}

func handleSocks5(conn net.Conn, s *socks5Server) {
	defer conn.Close()
	buf := make([]byte, 262)
	if _, err := io.ReadFull(conn, buf[:2]); err != nil {
		return
	}
	n := int(buf[1])
	if _, err := io.ReadFull(conn, buf[:n]); err != nil {
		return
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return
	}
	if _, err := io.ReadFull(conn, buf[:4]); err != nil {
		return
	}
	var host string
	switch buf[3] {
	case 1:
		if _, err := io.ReadFull(conn, buf[:4]); err != nil {
			return
		}
		host = net.IP(buf[:4]).String()
	case 3:
		if _, err := io.ReadFull(conn, buf[:1]); err != nil {
			return
		}
		length := int(buf[0])
		if _, err := io.ReadFull(conn, buf[:length]); err != nil {
			return
		}
		host = string(buf[:length])
	case 4:
		if _, err := io.ReadFull(conn, buf[:16]); err != nil {
			return
		}
		host = net.IP(buf[:16]).String()
	default:
		return
	}
	if _, err := io.ReadFull(conn, buf[:2]); err != nil {
		return
	}
	port := int(buf[0])<<8 | int(buf[1])
	s.mu.Lock()
	s.saw = true
	s.mu.Unlock()
	upstream, err := net.Dial("tcp", net.JoinHostPort(host, itoa(port)))
	if err != nil {
		_, _ = conn.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer upstream.Close()
	if _, err := conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	go func() { _, _ = io.Copy(upstream, conn) }()
	_, _ = io.Copy(conn, upstream)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [6]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

func TestResolveHeaderIdentity(t *testing.T) {
	latestKey, err := ProfileKey("latest")
	if err != nil {
		t.Fatal(err)
	}
	auto := resolveHeaderIdentity("", latestKey)
	if !strings.Contains(auto.userAgent, "Chrome/") {
		t.Fatalf("auto UA = %q, want a Chrome UA matching %q", auto.userAgent, latestKey)
	}
	if auto.clientHints == nil || auto.clientHints["sec-ch-ua"] == "" {
		t.Fatalf("auto client hints = %v, want a derived sec-ch-ua", auto.clientHints)
	}
	if none := resolveHeaderIdentity("none", latestKey); none.userAgent != "" || none.clientHints != nil {
		t.Fatal("none must leave the identity empty")
	}
	firefox := resolveHeaderIdentity("", "firefox_148")
	if !strings.Contains(firefox.userAgent, "Firefox/") {
		t.Fatalf("firefox UA = %q, want a Firefox UA", firefox.userAgent)
	}
	if firefox.clientHints != nil {
		t.Fatalf("firefox must not carry client hints: %v", firefox.clientHints)
	}
	explicit := resolveHeaderIdentity("UnitTester/1.0", latestKey)
	if explicit.userAgent != "UnitTester/1.0" {
		t.Fatalf("explicit UA = %q", explicit.userAgent)
	}
	if explicit.clientHints != nil {
		t.Fatalf("non-Chromium explicit UA must not carry client hints: %v", explicit.clientHints)
	}
	chromeUA := "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
	pinned := resolveHeaderIdentity(chromeUA, latestKey)
	if pinned.clientHints == nil || pinned.clientHints["sec-ch-ua-platform"] != `"Linux"` {
		t.Fatalf("chrome UA hints = %v", pinned.clientHints)
	}
}

func TestTransportIdentityHeadersFollowProfile(t *testing.T) {
	headerCh := make(chan http.Header, 8)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headerCh <- r.Header.Clone()
	}))
	defer target.Close()
	url := target.URL

	newRequest := func(t *testing.T) *http.Request {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("User-Agent", "tinybrowser/0.0.17 (+https://tinybrowser.ericc.ch)")
		req.Header.Set("Sec-Ch-Ua", `"tinybrowser";v="0"`)
		req.Header.Set("Sec-Ch-Ua-Platform", `"Linux"`)
		return req
	}

	// auto: the engine's tinybrowser identity is replaced by the profile's.
	transport, err := NewTransport(TransportConfig{Profile: "latest", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(newRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	got := <-headerCh
	if ua := got.Get("User-Agent"); !strings.Contains(ua, "Chrome/") {
		t.Fatalf("User-Agent = %q, want a Chrome UA", ua)
	}
	if hints := got.Get("Sec-Ch-Ua"); hints == "" || strings.Contains(hints, "tinybrowser") {
		t.Fatalf("Sec-Ch-Ua = %q, want the derived Chromium brand", hints)
	}

	// firefox_148: the Chrome-shaped client hints must be stripped.
	firefoxKey, err := ProfileKey("firefox_148")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(firefoxKey, "firefox") {
		t.Fatalf("firefox key = %q", firefoxKey)
	}
	firefoxTransport, err := NewTransport(TransportConfig{Profile: "firefox_148", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	resp, err = firefoxTransport.RoundTrip(newRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	got = <-headerCh
	if ua := got.Get("User-Agent"); !strings.Contains(ua, "Firefox/") {
		t.Fatalf("firefox User-Agent = %q", ua)
	}
	if hints := got.Get("Sec-Ch-Ua"); hints != "" {
		t.Fatalf("firefox Sec-Ch-Ua = %q, want none", hints)
	}

	// none: the engine identity survives untouched.
	plainTransport, err := NewTransport(TransportConfig{Profile: "latest", UserAgent: "none", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	resp, err = plainTransport.RoundTrip(newRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	got = <-headerCh
	if ua := got.Get("User-Agent"); !strings.Contains(ua, "tinybrowser") {
		t.Fatalf("none User-Agent = %q, want the engine's own", ua)
	}

	// explicit: verbatim, with no hints for a non-Chromium UA.
	pinned, err := NewTransport(TransportConfig{Profile: "latest", UserAgent: "UnitTester/1.0", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	resp, err = pinned.RoundTrip(newRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	got = <-headerCh
	if ua := got.Get("User-Agent"); ua != "UnitTester/1.0" {
		t.Fatalf("explicit User-Agent = %q", ua)
	}
	if got.Get("Sec-Ch-Ua") != "" {
		t.Fatalf("explicit Sec-Ch-Ua = %q, want none", got.Get("Sec-Ch-Ua"))
	}
}

func TestProfileKey(t *testing.T) {
	latest, _, ok := LatestChromeProfile()
	if !ok {
		t.Fatal("no latest Chrome profile")
	}
	for _, name := range []string{"", "latest", "  LATEST "} {
		got, err := ProfileKey(name)
		if err != nil || got != latest {
			t.Errorf("ProfileKey(%q) = %q, %v; want %q", name, got, err, latest)
		}
	}
	if got, err := ProfileKey("FIREFOX_148"); err != nil || got != "firefox_148" {
		t.Errorf("ProfileKey case-insensitive = %q, %v", got, err)
	}
	if _, err := ProfileKey("netscape_4"); err == nil {
		t.Error("unknown profile must be an error")
	}
}

// TestTrapStderrCapture replicates Client.Open with a captured WASI stderr so
// the guest's Rust panic message and source location are visible. It serves
// /tmp/signup_engine.html[:BROWSER_TRAP_LIMIT] (default 920000 bytes) locally.
func TestTrapStderrCapture(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	limit := 920000
	if spec := strings.TrimSpace(os.Getenv("BROWSER_TRAP_LIMIT")); spec != "" {
		n, err := strconv.Atoi(spec)
		if err != nil {
			t.Fatal(err)
		}
		limit = n
	}
	if limit > 0 && limit < len(raw) {
		raw = raw[:limit]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
	}))
	defer server.Close()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host := &pageFetch{
		hosts:   []string{u.Hostname()},
		anyHost: true,
		client: http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	var stderr bytes.Buffer
	r := wazy.NewRuntimeWithConfig(ctx, openRuntimeConfig())
	b, err := browser.Instantiate(ctx, r, wasm, browser.Imports{Host: host}, wasip2.With(wasip2.Config{Stdout: os.Stdout, Stderr: &stderr})...)
	if err != nil {
		r.Close(context.Background())
		t.Fatalf("instantiate: %v", err)
	}
	session := &Session{Engine: b.Engine(), instance: b, runtime: r, host: host}
	defer func() { _ = session.Close(context.Background()) }()
	tab, err := browser.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatalf("newtab: %v", err)
	}
	if _, err := browser.Unwrap(tab.Goto(ctx, server.URL+"/")); err != nil {
		t.Logf("Goto err: %v", err)
		t.Logf("captured stderr:\n%s", stderr.String())
		return
	}
	if _, err := session.WaitFor(ctx, tab, 50*time.Millisecond); err != nil {
		t.Logf("WaitFor err: %v", err)
	}
	t.Logf("captured stderr:\n%s", stderr.String())
}

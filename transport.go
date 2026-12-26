package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/malivvan/client"
	"github.com/malivvan/client/profiles"
	"github.com/malivvan/client/stealth"
)

// TransportConfig selects the browser-mimicking transport shared by the
// virtual browser and the web_* tools.
type TransportConfig struct {
	// Profile is a profiles.MappedTLSClients key, or "" / "latest" for the
	// newest Chrome profile available at call time.
	Profile string
	// UserAgent overrides the HTTP identity: "" or "auto" derives the
	// User-Agent (and Chromium client hints) that matches the profile's TLS
	// signature; "none" leaves requests untouched; any other value is used
	// verbatim, with client hints derived from it when it is Chrome-like.
	UserAgent string
	// Proxy is "socks5://host:port", "http://user:pass@host:port" or "".
	Proxy string
	// Timeout bounds one request; zero uses 30 seconds.
	Timeout time.Duration
	// AllowHosts is the outbound host allowlist (bare host or *.wildcard).
	// Empty permits any https host and loopback http, matching the toolkit's
	// Network policy.
	AllowHosts []string
	// InsecureSkipVerify disables TLS certificate verification (tests only).
	InsecureSkipVerify bool
}

// NewTransport builds a *client.HttpClient wrapped as a stdlib http.RoundTripper
// via client.NewStdlibTransport, so it can be handed to the browser engine and
// to net/http.Client for web_fetch and web_search.
func NewTransport(cfg TransportConfig) (http.RoundTripper, error) {
	profile, err := ResolveProfile(cfg.Profile)
	if err != nil {
		return nil, err
	}
	profileKey, err := ProfileKey(cfg.Profile)
	if err != nil {
		return nil, err
	}
	identity := resolveHeaderIdentity(cfg.UserAgent, profileKey)
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	allowHosts := normalizeHosts(cfg.AllowHosts)
	opts := []client.HttpClientOption{
		client.WithClientProfile(profile),
		client.WithTimeoutMilliseconds(int(timeout.Milliseconds())),
		client.WithCookieJar(client.NewCookieJar()),
		client.WithProtocolRacing(),
		client.WithCatchPanics(),
	}
	if cfg.InsecureSkipVerify {
		opts = append(opts, client.WithInsecureSkipVerify())
	}
	proxy := strings.TrimSpace(cfg.Proxy)
	if proxy != "" {
		if err := validateProxyURL(proxy); err != nil {
			return nil, err
		}
		opts = append(opts, client.WithProxyUrl(proxy))
	} else {
		opts = append(opts, client.WithDialContext(guardedDialContext(allowHosts, timeout)))
	}
	var guarded http.RoundTripper
	build := func() (err error) {
		// Defend against a panic in the client module's construction; the
		// request path is also recovered in guardedTransport.RoundTrip.
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("browser: build transport: %v", r)
			}
		}()
		hc, cerr := client.NewHttpClient(client.NewNoopLogger(), opts...)
		if cerr != nil {
			return fmt.Errorf("browser: build transport: %w", cerr)
		}
		guarded = &guardedTransport{
			next:       client.NewStdlibTransport(hc),
			allowHosts: allowHosts,
			identity:   identity,
		}
		return nil
	}
	if err := build(); err != nil {
		return nil, err
	}
	return guarded, nil
}

func validateProxyURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid proxy URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return fmt.Errorf("proxy scheme %q is not supported (use http, https or socks5)", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return errors.New("proxy URL has no host")
	}
	return nil
}

// guardedDialContext refuses to dial private, link-local, multicast or
// unspecified addresses (loopback stays reachable for local development and
// tests) and enforces the host allowlist before DNS resolution.
func guardedDialContext(allowHosts []string, timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if len(allowHosts) > 0 && !hostInAllowlist(allowHosts, host) {
			return nil, fmt.Errorf("browser: host %q is not in networkAllowHosts", host)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no addresses returned for %s", host)
		}
		for _, ip := range ips {
			if BlockedIP(ip.IP) {
				return nil, fmt.Errorf("refusing to fetch %s: resolves to blocked address %s", host, ip.IP)
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}
}

type guardedTransport struct {
	next       http.RoundTripper
	allowHosts []string
	// identity is the HTTP identity applied to every request so the headers
	// agree with the TLS fingerprint (an empty identity leaves requests as
	// the engine composed them).
	identity headerIdentity
}

// headerIdentity is a User-Agent paired with the Client Hints derived from
// it. clientHints is nil for non-Chromium identities (Firefox and Safari
// send no client hints, and a Chromium profile must not send leftovers).
type headerIdentity struct {
	userAgent   string
	clientHints map[string]string
}

// resolveHeaderIdentity maps a TransportConfig.UserAgent override plus the
// transport's profile key onto the identity every request should present.
func resolveHeaderIdentity(override, profileKey string) headerIdentity {
	switch strings.ToLower(strings.TrimSpace(override)) {
	case "", "auto":
		ua := profileUserAgentFor(profileKey)
		if ua == "" {
			return headerIdentity{}
		}
		return headerIdentity{userAgent: ua, clientHints: stealth.ClientHintsHeaders(ua)}
	case "none":
		return headerIdentity{}
	default:
		ua := strings.TrimSpace(override)
		return headerIdentity{userAgent: ua, clientHints: stealth.ClientHintsHeaders(ua)}
	}
}

// profileUserAgentFor returns the User-Agent the client module pairs with a
// TLS profile, preferring the OS variant that matches this machine over the
// library's first match (Windows where available). An empty result means no
// built-in entry matches; callers then leave the identity untouched rather
// than present a mismatched UA.
func profileUserAgentFor(profileKey string) string {
	target := stealthProfileFor(profileKey)
	if target == "" {
		return ""
	}
	if osVariant, ok := map[string]string{
		"darwin": "macos", "linux": "linux", "windows": "windows",
	}[runtime.GOOS]; ok {
		for _, bp := range stealth.BuiltinProfiles {
			if bp.TLSProfile == target && bp.OS == osVariant && !bp.Mobile {
				return bp.UserAgent
			}
		}
	}
	return stealth.UserAgentForProfile(target)
}

// stealthProfileFor maps a profiles.MappedTLSClients key onto the closest
// built-in stealth identity: the same browser family with the largest version
// not newer than the configured profile — a User-Agent must never describe a
// newer browser than the TLS fingerprint it travels with. Keys with no
// built-in family member at all map to "" and leave the identity untouched.
func stealthProfileFor(profileKey string) stealth.TLSProfile {
	family, version := profileFamilyVersion(profileKey)
	if family == "" {
		// "latest" (and the empty alias) means the newest built-in identity of
		// the default family: pages present a real-browser User-Agent instead
		// of the engine's own name, which bot detection treats as a tell.
		if key := strings.ToLower(strings.TrimSpace(profileKey)); key != "latest" && key != "" {
			return ""
		}
		family, version = "chrome", 1<<30
	}
	best, bestVersion := "", -1
	fallback, fallbackVersion := "", -1
	for _, bp := range stealth.BuiltinProfiles {
		name := string(bp.TLSProfile)
		f, v := profileFamilyVersion(name)
		if f != family {
			continue
		}
		if v > fallbackVersion {
			fallback, fallbackVersion = name, v
		}
		if v > version {
			continue
		}
		if v > bestVersion {
			best, bestVersion = name, v
		}
	}
	if best != "" {
		return stealth.TLSProfile(best)
	}
	return stealth.TLSProfile(fallback)
}

// profileFamilyVersion splits a profile key into its browser family and the
// leading version number ("chrome_154" → "chrome", 154; "safari_ios_18_5" →
// "safari_ios", 18; PSK suffixes are ignored).
func profileFamilyVersion(key string) (family string, version int) {
	key = strings.ToLower(strings.TrimSpace(key))
	for _, family := range []string{"safari_ios", "chrome", "firefox", "edge", "brave", "safari"} {
		if !strings.HasPrefix(key, family+"_") {
			continue
		}
		rest := key[len(family)+1:]
		if i := strings.IndexByte(rest, '_'); i >= 0 {
			rest = rest[:i]
		}
		n := 0
		for _, r := range rest {
			if r < '0' || r > '9' {
				return "", -1
			}
			n = n*10 + int(r-'0')
		}
		return family, n
	}
	return "", -1
}

// applyIdentity rewrites the request's identity headers in place. Values are
// replaced (not appended) so the engine's own header order is preserved; for
// non-Chromium identities the client hints are removed.
func (t *guardedTransport) applyIdentity(req *http.Request) {
	if t.identity.userAgent == "" || req.Header == nil {
		return
	}
	req.Header.Set("User-Agent", t.identity.userAgent)
	if t.identity.clientHints == nil {
		req.Header.Del("Sec-Ch-Ua")
		req.Header.Del("Sec-Ch-Ua-Mobile")
		req.Header.Del("Sec-Ch-Ua-Platform")
		return
	}
	for name, value := range t.identity.clientHints {
		req.Header.Set(name, value)
	}
}

func (t *guardedTransport) RoundTrip(req *http.Request) (resp *http.Response, err error) {
	// The client module is not guaranteed panic-free, so every outbound call is
	// recovered into an ordinary error even though WithCatchPanics is set.
	defer func() {
		if r := recover(); r != nil {
			resp = nil
			err = fmt.Errorf("browser: transport failure: %v", r)
		}
	}()
	if req == nil || req.URL == nil {
		return nil, errors.New("browser: nil request")
	}
	if err := CheckURLPolicy(req.URL, t.allowHosts); err != nil {
		return nil, err
	}
	t.applyIdentity(req)
	return t.next.RoundTrip(req)
}

func (t *guardedTransport) CloseIdleConnections() {
	if closer, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// Close releases the underlying transport's connections.
func (t *guardedTransport) Close() error {
	if closer, ok := t.next.(interface{ Close() error }); ok {
		return closer.Close()
	}
	t.CloseIdleConnections()
	return nil
}

// CheckURLPolicy applies the network policy to one outgoing URL: http(s) only,
// https or loopback http, no credentials in the URL, and the host must pass
// the allowlist when one is configured.
func CheckURLPolicy(u *url.URL, allowHosts []string) error {
	if u == nil {
		return errors.New("nil URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("URL scheme %q is not allowed (use https, or http only to loopback)", u.Scheme)
	}
	if u.User != nil {
		return errors.New("URLs carrying credentials are not allowed")
	}
	host := normalizeHostname(u.Hostname())
	if host == "" {
		return errors.New("URL has no host")
	}
	// A literal IP in a blocked range is refused before any DNS lookup.
	if ip := net.ParseIP(host); ip != nil && BlockedIP(ip) {
		return fmt.Errorf("refusing to fetch %s: resolves to blocked address %s", host, ip)
	}
	if scheme == "http" && !isLoopbackHostname(host) {
		return fmt.Errorf("http is only allowed to loopback addresses (got %q); use https", host)
	}
	if len(allowHosts) > 0 && !hostInAllowlist(allowHosts, host) {
		return fmt.Errorf("host %q is not in networkAllowHosts", host)
	}
	return nil
}

// BlockedIP reports whether an address is private, link-local, multicast or
// unspecified. Loopback stays reachable for local development and tests.
func BlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() {
		return false
	}
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified()
}

func normalizeHosts(hosts []string) []string {
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		if trimmed := normalizeHostname(host); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func normalizeHostname(host string) string {
	host = strings.TrimSpace(strings.ToLower(host))
	host = strings.Trim(host, "[]")
	return strings.TrimSuffix(host, ".")
}

func isLoopbackHostname(host string) bool {
	if normalizeHostname(host) == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func hostInAllowlist(allowHosts []string, host string) bool {
	host = normalizeHostname(host)
	for _, entry := range allowHosts {
		pattern := normalizeHostname(entry)
		if pattern == host {
			return true
		}
		if strings.HasPrefix(pattern, "*.") {
			suffix := pattern[1:]
			if len(host) > len(suffix) && strings.HasSuffix(host, suffix) {
				return true
			}
		}
	}
	return false
}

// hostnameOf extracts the host a browser tool should audit as its target.
func hostnameOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return normalizeHostname(u.Hostname())
}

// ResolveProfile maps a profile name ("chrome_154", "latest", "firefox_133",
// "safari_ios_18_0", …) to a profiles.ClientProfile. "latest" (and "") resolves
// to the newest Chrome profile available in profiles.MappedTLSClients at call
// time. Unknown names are an error naming the recognized keys.
func ResolveProfile(name string) (profiles.ClientProfile, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || key == "latest" {
		_, profile, ok := LatestChromeProfile()
		if !ok {
			return profiles.ClientProfile{}, errors.New("browser: no Chrome profile is available in github.com/malivvan/client")
		}
		return profile, nil
	}
	// Match mapped keys case-sensitively too: some profiles are *_PSK.
	if profile, ok := profiles.MappedTLSClients[name]; ok {
		return profile, nil
	}
	for keyName, profile := range profiles.MappedTLSClients {
		if strings.EqualFold(keyName, key) {
			return profile, nil
		}
	}
	keys := ProfileNames()
	preview := keys
	if len(preview) > 12 {
		preview = preview[:12]
	}
	return profiles.ClientProfile{}, fmt.Errorf("browser: unknown profile %q (recognized keys include %s)", name, strings.Join(preview, ", "))
}

// ProfileKey resolves a profile name to the canonical profiles.MappedTLSClients
// key the HTTP identity is looked up by: "latest" (and "") becomes the newest
// Chrome key, known keys normalize to their canonical spelling, unknown names
// are an error.
func ProfileKey(name string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || key == "latest" {
		latest, _, ok := LatestChromeProfile()
		if !ok {
			return "", errors.New("browser: no Chrome profile is available in github.com/malivvan/client")
		}
		return latest, nil
	}
	if _, ok := profiles.MappedTLSClients[key]; ok {
		return key, nil
	}
	for known := range profiles.MappedTLSClients {
		if strings.EqualFold(known, key) {
			return known, nil
		}
	}
	return "", fmt.Errorf("browser: unknown profile %q", name)
}

// LatestChromeProfile returns the highest chrome_N profile key present in the
// client module's MappedTLSClients. It never uses profiles.DefaultClientProfile,
// which is pinned and would drift behind an upgrade.
func LatestChromeProfile() (string, profiles.ClientProfile, bool) {
	bestKey := ""
	bestVersion := -1
	for key := range profiles.MappedTLSClients {
		lower := strings.ToLower(key)
		if !strings.HasPrefix(lower, "chrome_") {
			continue
		}
		suffix := lower[len("chrome_"):]
		if strings.Contains(suffix, "_") {
			continue
		}
		n, err := strconv.Atoi(suffix)
		if err != nil || n <= bestVersion {
			continue
		}
		bestVersion = n
		bestKey = key
	}
	if bestKey == "" {
		return "", profiles.ClientProfile{}, false
	}
	return bestKey, profiles.MappedTLSClients[bestKey], true
}

// ProfileNames lists the profile keys the client module recognizes, Chrome
// profiles first (newest first), then the rest alphabetically.
func ProfileNames() []string {
	var chrome, others []string
	for key := range profiles.MappedTLSClients {
		if strings.HasPrefix(strings.ToLower(key), "chrome_") {
			chrome = append(chrome, key)
		} else {
			others = append(others, key)
		}
	}
	sort.Slice(chrome, func(i, j int) bool {
		vi := chromeVersion(chrome[i])
		vj := chromeVersion(chrome[j])
		if vi != vj {
			return vi > vj
		}
		return chrome[i] < chrome[j]
	})
	sort.Strings(others)
	return append(chrome, others...)
}

// ProfileOptions is the curated list the Settings console offers: "latest"
// first, then a handful of stable recent profiles so the select stays short.
func ProfileOptions() []string {
	out := []string{"latest"}
	latestKey, _, ok := LatestChromeProfile()
	if ok {
		out = append(out, latestKey)
	}
	for _, key := range []string{"chrome_152", "chrome_150", "chrome_146", "chrome_144", "chrome_133", "firefox_148", "firefox_133", "safari_27_2", "safari_ios_18_5"} {
		if _, ok := profiles.MappedTLSClients[key]; !ok {
			continue
		}
		exists := false
		for _, existing := range out {
			if existing == key {
				exists = true
				break
			}
		}
		if !exists {
			out = append(out, key)
		}
	}
	return out
}

func chromeVersion(key string) int {
	lower := strings.ToLower(key)
	if !strings.HasPrefix(lower, "chrome_") {
		return -1
	}
	suffix := lower[len("chrome_"):]
	if idx := strings.Index(suffix, "_"); idx >= 0 {
		suffix = suffix[:idx]
	}
	n, _ := strconv.Atoi(suffix)
	return n
}

// coherenceInitScript returns the page-coherence init script for a context
// User-Agent. An empty userAgent leaves the engine's own identity in place.
// The script is registered on every page context before any document script
// runs. The engine's JavaScript surface (navigator/window) is built for
// the neutral "tinybrowser" identity by default, and even when the context is
// given a Chrome User-Agent several automation tells remain: navigator.webdriver
// is true, navigator.plugins/mimeTypes are empty, window.chrome is absent and
// the Permissions API is missing. This script makes the JS surface agree with
// the UA the HTTP transport presents, so a site that checks for a real browser
// does not see a contradictory environment.
//
// Every patch is wrapped so a hostile page or a missing interface cannot throw
// out of the init script.
func coherenceInitScript(userAgent string) string {
	return strings.ReplaceAll(coherenceInitScriptTemplate, "__ANIMA_UA_QUOTED__", strconv.Quote(userAgent))
}

const coherenceInitScriptTemplate = `(() => {
  try {
    const define = (obj, prop, desc) => {
      try {
        Object.defineProperty(obj, prop, Object.assign({ configurable: true }, desc));
      } catch (_) {}
    };
    const nav = globalThis.navigator;
    if (!nav) return;
    const proto = Object.getPrototypeOf(nav) || nav;
    const wantUA = __ANIMA_UA_QUOTED__;
    const actualUA = String(nav.userAgent || '');
    const ua = wantUA && wantUA !== actualUA ? wantUA : actualUA;
    const chromeLike = /Chrome\//.test(ua);
    const worker = typeof importScripts === 'function' && typeof document === 'undefined';

    // navigator must agree with the identity the HTTP transport presents:
    // sites compare navigator.userAgent against the User-Agent header and the
    // claimed browser family; a mismatch (or the engine's own name) is a tell.
    if (wantUA && wantUA !== actualUA) {
      define(proto, 'userAgent', { get() { return wantUA; }, enumerable: true });
      define(proto, 'appVersion', { get() { return wantUA.replace(/^Mozilla\//, ''); }, enumerable: true });
      if (chromeLike) {
        define(proto, 'vendor', { get() { return 'Google Inc.'; }, enumerable: true });
      }
    }

    // navigator.webdriver must not be true: sites treat it as an automation flag.
    define(proto, 'webdriver', { get() { return false; }, enumerable: true });
    try {
      if (Object.prototype.hasOwnProperty.call(nav, 'webdriver')) delete nav.webdriver;
    } catch (_) {}

    // Keep navigator.platform and userAgentData.platform consistent with the UA.
    let navPlatform = String(nav.platform || '');
    let highPlatform = 'Linux';
    if (/Windows NT/i.test(ua)) {
      navPlatform = 'Win32';
      highPlatform = 'Windows';
    } else if (/Mac OS X|Macintosh/i.test(ua)) {
      navPlatform = 'MacIntel';
      highPlatform = 'macOS';
    } else if (/Android/i.test(ua)) {
      navPlatform = 'Linux armv8l';
      highPlatform = 'Android';
    } else if (/CrOS/i.test(ua)) {
      navPlatform = 'Linux x86_64';
      highPlatform = 'Chrome OS';
    } else if (/Linux/i.test(ua)) {
      navPlatform = /aarch64|arm64/i.test(ua) ? 'Linux aarch64' : 'Linux x86_64';
      highPlatform = 'Linux';
    }
    if (navPlatform && navPlatform !== nav.platform) {
      define(proto, 'platform', { get() { return navPlatform; }, enumerable: true });
    }

    // navigator.languages: never empty when a language is configured.
    try {
      const langs = nav.languages;
      if (!langs || !langs.length) {
        const list = Object.freeze(['en-US', 'en']);
        define(proto, 'languages', { get() { return list; }, enumerable: true });
        define(proto, 'language', { get() { return list[0]; }, enumerable: true });
      }
    } catch (_) {}

    // navigator.plugins / navigator.mimeTypes: Chrome always exposes the PDF
    // viewer entries; empty arrays are a strong automation tell.
    if (chromeLike && !worker && (!nav.plugins || nav.plugins.length === 0 || !nav.mimeTypes || nav.mimeTypes.length === 0)) {
      const makeArray = (Proto, tag, items) => {
        const arr = Object.create(Proto && Proto.prototype ? Proto.prototype : Object.prototype);
        items.forEach((entry, i) => {
          define(arr, String(i), { value: entry, enumerable: false });
        });
        define(arr, 'length', { value: items.length, enumerable: true });
        define(arr, 'item', {
          value: function item(i) { return items[i] || null; },
          writable: true, enumerable: true,
        });
        define(arr, 'namedItem', {
          value: function namedItem(name) {
            for (const entry of items) {
              if (entry && entry.name === name) return entry;
            }
            return null;
          },
          writable: true, enumerable: true,
        });
        if (tag === 'PluginArray') {
          define(arr, 'refresh', { value: function refresh() {}, writable: true, enumerable: true });
        }
        define(arr, Symbol.toStringTag, { value: tag });
        return arr;
      };
      const mime = {
        type: 'application/pdf',
        suffixes: 'pdf',
        description: 'Portable Document Format',
      };
      const names = [
        ['PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'],
        ['Chrome PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'],
        ['Chromium PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'],
        ['Microsoft Edge PDF Viewer', 'internal-pdf-viewer', 'Portable Document Format'],
        ['WebKit built-in PDF', 'internal-pdf-viewer', 'Portable Document Format'],
      ];
      const pluginItems = names.map(([name, filename, description]) => {
        const plugin = {
          name, filename, description, length: 1,
          0: mime,
          item(i) { return i === 0 ? mime : null; },
          namedItem(n) { return n === mime.type ? mime : null; },
        };
        return plugin;
      });
      const plugins = makeArray(globalThis.PluginArray, 'PluginArray', pluginItems);
      const mimeTypes = makeArray(globalThis.MimeTypeArray, 'MimeTypeArray', [mime]);
      define(proto, 'plugins', { get() { return plugins; }, enumerable: true });
      define(proto, 'mimeTypes', { get() { return mimeTypes; }, enumerable: true });
    }

    // Minimal Permissions API so permission probes resolve instead of throwing.
    if (!worker && (!nav.permissions || typeof nav.permissions.query !== 'function')) {
      const permissions = {
        query(descriptor) {
          const name = descriptor && descriptor.name;
          let state = 'prompt';
          if (name === 'notifications' && typeof Notification !== 'undefined') {
            if (Notification.permission === 'granted') state = 'granted';
            else if (Notification.permission === 'denied') state = 'denied';
          }
          const status = {
            state,
            onchange: null,
            addEventListener() {},
            removeEventListener() {},
            dispatchEvent() { return true; },
          };
          return Promise.resolve(status);
        },
      };
      define(proto, 'permissions', { get() { return permissions; }, enumerable: true });
    }

    // window.chrome: present for a Chrome-like UA, absent otherwise.
    if (chromeLike && !worker) {
      if (!globalThis.chrome || typeof globalThis.chrome !== 'object') {
        const now = Date.now();
        const chrome = {
          app: {
            isInstalled: false,
            InstallState: { DISABLED: 'disabled', INSTALLED: 'installed', NOT_INSTALLED: 'not_installed' },
            RunningState: { CANNOT_RUN: 'cannot_run', READY_TO_RUN: 'ready_to_run', RUNNING: 'running' },
            getDetails() { return null; },
            getIsInstalled() { return false; },
          },
          runtime: {
            OnInstalledReason: {
              CHROME_UPDATE: 'chrome_update',
              INSTALL: 'install',
              SHARED_MODULE_UPDATE: 'shared_module_update',
              UPDATE: 'update',
            },
            PlatformOs: { ANDROID: 'android', CROS: 'cros', LINUX: 'linux', MAC: 'mac', OPENBSD: 'openbsd', WIN: 'win' },
            PlatformArch: { ARM: 'arm', ARM64: 'arm64', MIPS: 'mips', MIPS64: 'mips64', X86_32: 'x86-32', X86_64: 'x86-64' },
            connect() {},
            sendMessage() {},
          },
          csi() { return { onloadT: now, startE: now, pageT: 0, tran: 15 }; },
          loadTimes() {
            return {
              requestTime: now / 1000, startLoadTime: now / 1000, commitLoadTime: now / 1000,
              finishDocumentLoadTime: now / 1000, finishLoadTime: now / 1000,
              firstPaintTime: now / 1000, firstPaintAfterLoadTime: 0, navigationType: 'Other',
              wasFetchedViaSpdy: true, wasNpnNegotiated: true, npnNegotiatedProtocol: 'h2',
              wasAlternateProtocolAvailable: false, connectionInfo: 'h2',
            };
          },
        };
        try {
          Object.defineProperty(globalThis, 'chrome', {
            value: chrome, writable: true, configurable: true, enumerable: true,
          });
        } catch (_) {
          globalThis.chrome = chrome;
        }
      }
    } else if (!chromeLike) {
      try {
        if (globalThis.chrome !== undefined) delete globalThis.chrome;
      } catch (_) {}
    }

    // userAgentData coherence: a Chrome UA with an empty brands list is a tell.
    if (chromeLike && !worker && nav.userAgentData) {
      try {
        const brands = nav.userAgentData.brands;
        if (!brands || brands.length === 0) {
          const match = ua.match(/(?:Chrome|Chromium)\/(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:\.(\d+))?/);
          if (match) {
            const major = match[1];
            const full = [match[1], match[2] || '0', match[3] || '0', match[4] || '0'].join('.');
            const brandList = Object.freeze([
              Object.freeze({ brand: 'Not.A/Brand', version: '99' }),
              Object.freeze({ brand: 'Chromium', version: major }),
              Object.freeze({ brand: 'Google Chrome', version: major }),
            ]);
            const fullList = Object.freeze([
              Object.freeze({ brand: 'Not.A/Brand', version: '99.0.0.0' }),
              Object.freeze({ brand: 'Chromium', version: full }),
              Object.freeze({ brand: 'Google Chrome', version: full }),
            ]);
            const uad = {
              get brands() { return brandList; },
              get mobile() { return false; },
              get platform() { return highPlatform; },
              getHighEntropyValues(hints) {
                const out = { brands: brandList, mobile: false, platform: highPlatform };
                const list = Array.isArray(hints) ? hints : [];
                if (list.includes('architecture')) out.architecture = /arm|aarch64/i.test(navPlatform) ? 'arm' : 'x86';
                if (list.includes('bitness')) out.bitness = '64';
                if (list.includes('formFactors')) out.formFactors = ['Desktop'];
                if (list.includes('fullVersionList')) out.fullVersionList = fullList;
                if (list.includes('model')) out.model = '';
                if (list.includes('platformVersion')) out.platformVersion = '';
                if (list.includes('uaFullVersion')) out.uaFullVersion = full;
                if (list.includes('wow64')) out.wow64 = false;
                return Promise.resolve(out);
              },
              toJSON() { return { brands: brandList, mobile: false, platform: highPlatform }; },
            };
            define(proto, 'userAgentData', { get() { return uad; }, enumerable: true });
            if (typeof globalThis.NavigatorUAData !== 'function') {
              define(globalThis, 'NavigatorUAData', {
                value: function NavigatorUAData() {}, writable: true, configurable: true,
              });
            }
          }
        }
      } catch (_) {}
    }
  } catch (_) {}
})();`

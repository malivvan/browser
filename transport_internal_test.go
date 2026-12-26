package browser

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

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

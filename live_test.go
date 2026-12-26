package browser_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

// TestBodyShapeCliff separates response body size from DOM node count: a
// 1.5MB page built from one huge text node, the same size as many small
// nodes, and a small body with many nodes. Runs when BROWSER_LIVE_TESTS=1.
func TestBodyShapeCliff(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	const big = 1500 << 10
	cases := []struct {
		name string
		html string
	}{
		{"1.5MB-one-text-node", "<html><head><title>t</title></head><body><div id=m>" + strings.Repeat("x", big) + "MARKER-OK</div></body></html>"},
		{"1.5MB-comment", "<html><head><title>t</title></head><body><!--" + strings.Repeat("x", big) + "--><p id=m>MARKER-OK</p></body></html>"},
		{"30k-nodes-small-body", "<html><head><title>t</title></head><body>" + strings.Repeat("<span>i</span>", 30000) + "<p id=m>MARKER-OK</p></body></html>"},
		{"120k-nodes-small-body", "<html><head><title>t</title></head><body>" + strings.Repeat("<b>i</b>", 120000) + "<p id=m>MARKER-OK</p></body></html>"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(tc.html))
			}))
			defer server.Close()
			u, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			session, err := (browser.Client{AnyHost: true}).Open(ctx, u.Hostname())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = session.Close(context.Background()) }()
			tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+"/")); err != nil {
				t.Fatalf("Goto: %v", err)
			}
			if _, err := session.WaitFor(ctx, tab, time.Second); err != nil {
				t.Fatalf("WaitFor: %v", err)
			}
			text, err := bindings.Unwrap(tab.Text(ctx))
			if err != nil {
				t.Fatalf("Text: %v", err)
			}
			if !strings.Contains(text, "MARKER-OK") {
				t.Fatalf("marker missing: %.100q", text)
			}
			t.Logf("%s rendered fine (%d bytes)", tc.name, len(tc.html))
		})
	}
}

// TestResponseBodySizeCliff finds the response body size above which the
// engine's complete-fetch traps. It runs only when BROWSER_LIVE_TESTS is set.
func TestResponseBodySizeCliff(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	sizes := []int{256 << 10, 600 << 10, 900 << 10, 1100 << 10, 1197557, 1500 << 10, 3000 << 10}
	for _, size := range sizes {
		name := fmt.Sprintf("%dKB", size>>10)
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()

			marker := "size-cliff-" + strconv.Itoa(size)
			var body strings.Builder
			body.WriteString("<html><head><title>cliff</title></head><body>")
			filler := "<p>filler line with padding text</p>"
			for body.Len()+len(filler) <= size && body.Len() < size {
				body.WriteString(filler)
			}
			for body.Len() < size {
				body.WriteByte('x')
			}
			body.WriteString("<p id=marker>" + marker + "</p></body></html>")
			html := body.String()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(html))
			}))
			defer server.Close()

			u, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			session, err := (browser.Client{AnyHost: true}).Open(ctx, u.Hostname())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = session.Close(context.Background()) }()

			tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+"/")); err != nil {
				t.Fatalf("size %d: Goto: %v", size, err)
			}
			if _, err := session.WaitFor(ctx, tab, time.Second); err != nil {
				t.Fatalf("size %d: WaitFor: %v", size, err)
			}
			text, err := bindings.Unwrap(tab.Text(ctx))
			if err != nil {
				t.Fatalf("size %d: Text: %v", size, err)
			}
			if !strings.Contains(text, marker) {
				t.Fatalf("size %d: marker missing, got %.100q", size, text)
			}
			t.Logf("size %d rendered fine", size)
		})
	}
}

// TestRedirectChainGzipCookiesAndNonASCIIHeaderDoNotCrashEngine reproduces the
// Google SignUp fetch shape: a redirect chain with gzip bodies, a Set-Cookie
// storm and non-ASCII response header bytes. Completing one of those fetches
// must not trap the wasm engine.
func TestRedirectChainGzipCookiesAndNonASCIIHeaderDoNotCrashEngine(t *testing.T) {
	requireFull(t)
	ctx := t.Context()
	finalMarker := "signup-ready"
	cookieCounter := regexp.MustCompile(`cookies-(\d+)`)

	gzipPage := func(w http.ResponseWriter, status int, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(status)
		zw := gzip.NewWriter(w)
		_, _ = zw.Write([]byte(body))
		_ = zw.Close()
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SignUp":
			for i := 0; i < 12; i++ {
				w.Header().Add("Set-Cookie", fmt.Sprintf("c%d=v%d; Path=/; HttpOnly", i, i))
			}
			// A raw non-ASCII byte in a response header must be passed to the
			// component in its isomorphic form, never as invalid UTF-8.
			w.Header()["X-Note"] = []string{"caf\xe9"}
			w.Header().Set("Location", "/lifecycle/steps/signup/name?hl=en")
			gzipPage(w, http.StatusFound, `<html><body>redirecting</body></html>`)
		case "/lifecycle/steps/signup/name":
			for i := 0; i < 12; i++ {
				w.Header().Add("Set-Cookie", fmt.Sprintf("d%d=v%d; Path=/", i, i))
			}
			w.Header()["X-Note"] = []string{"caf\xc3\xa9"}
			cookies := 0
			for _, pair := range strings.Split(r.Header.Get("Cookie"), ";") {
				if strings.TrimSpace(pair) != "" {
					cookies++
				}
			}
			body := `<html><body>` +
				strings.Repeat("<span>row</span>", 2000) +
				`<p id="marker">` + finalMarker + `</p><p>cookies-` + strconv.Itoa(cookies) + `</p></body></html>`
			gzipPage(w, http.StatusOK, body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	session, err := (browser.Client{AnyHost: true}).Open(ctx, u.Hostname())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close(context.Background()) }()

	tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+"/SignUp?hl=en")); err != nil {
		t.Fatal(err)
	}
	if _, err := session.WaitFor(ctx, tab, 50*time.Millisecond); err != nil {
		t.Fatalf("WaitFor after redirect chain: %v", err)
	}
	text, err := bindings.Unwrap(tab.Text(ctx))
	if err != nil {
		t.Fatalf("Text after redirect chain: %v", err)
	}
	if !strings.Contains(text, finalMarker) {
		t.Fatalf("page did not render: %q", text)
	}
	match := cookieCounter.FindStringSubmatch(text)
	if len(match) != 2 {
		t.Fatalf("cookie count missing from page: %q", text)
	}
	count, err := strconv.Atoi(match[1])
	if err != nil || count < 12 {
		t.Fatalf("cookies sent on final hop = %q, want at least 12", match[1])
	}
}

// TestLiveGoogleSignupDoesNotTrapEngine navigates the real engine to Google's
// SignUp flow. It runs only when BROWSER_LIVE_TESTS is set, because it needs
// network access. The fetch debug hook (BROWSER_FETCH_DEBUG) records
// every exchange so a trap can be attributed to the fetch that triggered it.
func TestLiveGoogleSignupDoesNotTrapEngine(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live network test; set BROWSER_LIVE_TESTS=1 to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	session, err := (browser.Client{AnyHost: true}).Open(ctx, "accounts.google.com")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close(context.Background()) }()

	tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Unwrap(tab.Goto(ctx, "https://accounts.google.com/signup?hl=en")); err != nil {
		t.Fatalf("Goto trapped the engine: %v", err)
	}
	if _, err := session.WaitFor(ctx, tab, 2*time.Second); err != nil {
		t.Fatalf("WaitFor: %v", err)
	}
	text, err := bindings.Unwrap(tab.Text(ctx))
	if err != nil {
		t.Fatalf("Text: %v", err)
	}
	if text == "" {
		t.Fatal("page rendered empty")
	}
	t.Logf("signup page text head: %.200q", text)
	if strings.Contains(text, "Sign up") || strings.Contains(text, "Create") || strings.Contains(text, "Google") {
		return
	}
	t.Fatalf("unexpected page content: %.400q", text)
}

// TestGoogleSignupReplay replays the exact bytes Google served for the SignUp
// name step, then bisects the content (truncations, script stripping) to find
// what makes complete-fetch trap. Runs when BROWSER_LIVE_TESTS=1.
func TestGoogleSignupReplay(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_TESTS") == "" {
		t.Skip("live engine test; set BROWSER_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	scriptRe := regexp.MustCompile(`(?s)<script\b.*?</script>\s*`)
	styleRe := regexp.MustCompile(`(?s)<style\b.*?</style>\s*`)
	noScript := scriptRe.ReplaceAll(raw, nil)
	noStyle := styleRe.ReplaceAll(raw, nil)
	neither := scriptRe.ReplaceAll(noStyle, nil)

	mux := http.NewServeMux()
	serve := func(body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(body)
		}
	}
	mux.HandleFunc("/full", serve(raw))
	mux.HandleFunc("/half", serve(raw[:len(raw)/2]))
	mux.HandleFunc("/quarter", serve(raw[:len(raw)/4]))
	mux.HandleFunc("/noscript", serve(noScript))
	mux.HandleFunc("/nostyle", serve(noStyle))
	mux.HandleFunc("/neither", serve(neither))
	server := httptest.NewServer(mux)
	defer server.Close()

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/quarter", "/half", "/full", "/noscript", "/nostyle", "/neither"} {
		path := path
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			session, err := (browser.Client{AnyHost: true}).Open(ctx, u.Hostname())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = session.Close(context.Background()) }()
			tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+path)); err != nil {
				t.Fatalf("Goto: %v", err)
			}
			if _, err := session.WaitFor(ctx, tab, time.Second); err != nil {
				t.Fatalf("WaitFor: %v", err)
			}
			text, err := bindings.Unwrap(tab.Text(ctx))
			if err != nil {
				t.Fatalf("Text: %v", err)
			}
			t.Logf("%s rendered fine, text head %.80q", path, strings.TrimSpace(text))
		})
	}
}

// Scratch harness for the live complete-fetch trap on accounts.google.com.
// Every mode is gated on BROWSER_LIVE_SCRATCH=1 so normal test runs skip it.
//
//	BROWSER_SCRATCH_MODE=plain    drive the live site with the default transport
//	BROWSER_SCRATCH_MODE=capture  same, but record every hop under BROWSER_SCRATCH_SINK
//	BROWSER_SCRATCH_MODE=drop     like capture, but drop/rewrite per env knobs:
//	  BROWSER_SCRATCH_DROP     comma-separated case-insensitive header-name substrings
//	                             to remove from every hop
//	  BROWSER_SCRATCH_KEEP     if set, drop every header whose name does NOT contain
//	                             one of these substrings
//	  BROWSER_SCRATCH_MAXBODY  truncate the body to this many bytes
//	BROWSER_SCRATCH_MODE=replay   re-serve the captured chain from a local server
type scratchTransport struct {
	base  http.RoundTripper
	tag   string
	hops  int
	drop  []string
	keep  []string
	maxBy int64
	sink  string
}

func (s *scratchTransport) matches(name string, list []string) bool {
	for _, pat := range list {
		if pat == "" {
			continue
		}
		if strings.Contains(strings.ToLower(name), strings.ToLower(pat)) {
			return true
		}
	}
	return false
}

func (s *scratchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := s.base.RoundTrip(req)
	if err != nil {
		fmt.Printf("SCRATCH hop %s #%d %s %s -> transport error: %v\n", s.tag, s.hops+1, req.Method, req.URL, err)
		return res, err
	}
	s.hops++
	body, readErr := io.ReadAll(res.Body)
	res.Body.Close()
	if readErr != nil {
		fmt.Printf("SCRATCH hop %s #%d read error: %v\n", s.tag, s.hops, readErr)
		return nil, readErr
	}
	names := make([]string, 0, len(res.Header))
	for name := range res.Header {
		names = append(names, name)
	}
	kept := 0
	for _, name := range names {
		if s.matches(name, s.drop) || (len(s.keep) > 0 && !s.matches(name, s.keep)) {
			delete(res.Header, name)
			continue
		}
		kept++
	}
	if s.maxBy > 0 && int64(len(body)) > s.maxBy {
		body = body[:s.maxBy]
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	res.ContentLength = int64(len(body))
	fmt.Printf("SCRATCH hop %s #%d %s %s -> %d kept-headers=%d body=%d\n", s.tag, s.hops, res.Proto, req.URL, res.StatusCode, kept, len(body))
	if s.sink != "" {
		dir := fmt.Sprintf("%s/%s-hop%02d", s.sink, s.tag, s.hops)
		_ = os.MkdirAll(dir, 0o755)
		var hdrs bytes.Buffer
		fmt.Fprintf(&hdrs, "GET %s\nSTATUS %d\n", req.URL, res.StatusCode)
		for name, values := range res.Header {
			for _, value := range values {
				fmt.Fprintf(&hdrs, "%s: %s\n", name, value)
			}
		}
		_ = os.WriteFile(dir+"/headers.txt", hdrs.Bytes(), 0o644)
		_ = os.WriteFile(dir+"/body.bin", body, 0o644)
	}
	return res, nil
}

func TestScratchLiveGoogleSignup(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_SCRATCH") == "" {
		t.Skip("live scratch test")
	}
	mode := os.Getenv("BROWSER_SCRATCH_MODE")
	if mode == "" {
		mode = "plain"
	}
	ctx := t.Context()
	target := "https://accounts.google.com/signup?hl=en"

	client := browser.Client{AnyHost: true}
	if mode == "drop" || mode == "capture" {
		tr := &scratchTransport{base: http.DefaultTransport, tag: mode}
		if drop := os.Getenv("BROWSER_SCRATCH_DROP"); drop != "" {
			tr.drop = strings.Split(drop, ",")
		}
		if keep := os.Getenv("BROWSER_SCRATCH_KEEP"); keep != "" {
			tr.keep = strings.Split(keep, ",")
		}
		if max := os.Getenv("BROWSER_SCRATCH_MAXBODY"); max != "" {
			n, err := strconv.ParseInt(max, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			tr.maxBy = n
		}
		if sink := os.Getenv("BROWSER_SCRATCH_SINK"); sink != "" {
			tr.sink = sink
			_ = os.MkdirAll(sink+"/"+mode, 0o755)
		}
		client.Transport = tr
	}

	session, err := client.Open(ctx, "accounts.google.com")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = session.Close(context.Background()) }()
	tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatalf("new tab: %v", err)
	}

	if _, err := bindings.Unwrap(tab.Goto(ctx, target)); err != nil {
		if strings.Contains(err.Error(), "unreachable") {
			t.Logf("TRAP confirmed in goto: %v", err)
			return
		}
		t.Fatalf("goto: %v", err)
	}
	if _, err := session.WaitFor(ctx, tab, 50*time.Millisecond); err != nil {
		if strings.Contains(err.Error(), "unreachable") {
			t.Logf("TRAP confirmed in wait: %v", err)
			return
		}
		t.Logf("wait: %v", err)
	}
	text, err := bindings.Unwrap(tab.Text(ctx))
	if err != nil {
		t.Logf("OK goto, text error: %v", err)
		return
	}
	t.Logf("OK rendered %d chars, head: %.120q", len(text), text)
}

func TestScratchReplayCaptured(t *testing.T) {
	if os.Getenv("BROWSER_LIVE_SCRATCH") == "" {
		t.Skip("live scratch test")
	}
	dir := os.Getenv("BROWSER_SCRATCH_REPLAY_DIR")
	if dir == "" {
		t.Skip("no replay dir")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	type hop struct {
		status  int
		loc     string
		headers map[string][]string
		body    []byte
	}
	var hops []hop
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "hop") {
			continue
		}
		raw, err := os.ReadFile(dir + "/" + e.Name() + "/headers.txt")
		if err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(dir + "/" + e.Name() + "/body.bin")
		if err != nil {
			t.Fatal(err)
		}
		h := hop{headers: map[string][]string{}, body: body}
		scanner := bufio.NewScanner(bytes.NewReader(raw))
		scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
		first := true
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case first && strings.HasPrefix(line, "GET "):
				first = false
			case strings.HasPrefix(line, "STATUS "):
				h.status, _ = strconv.Atoi(strings.TrimPrefix(line, "STATUS "))
			case strings.Contains(line, ": "):
				parts := strings.SplitN(line, ": ", 2)
				name := http.CanonicalHeaderKey(parts[0])
				if strings.EqualFold(parts[0], "location") {
					h.loc = parts[1]
					continue
				}
				if name == "Content-Length" || name == "Content-Encoding" || name == "Transfer-Encoding" {
					continue
				}
				h.headers[name] = append(h.headers[name], parts[1])
			}
		}
		hops = append(hops, h)
	}
	if len(hops) == 0 {
		t.Fatal("no hops captured")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := 0
		if idx := r.URL.Query().Get("hop"); idx != "" {
			i, _ = strconv.Atoi(idx)
		}
		if i >= len(hops) {
			i = len(hops) - 1
		}
		h := hops[i]
		for name, values := range h.headers {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
		if h.status >= 300 && h.status < 400 && h.loc != "" && i+1 < len(hops) {
			w.Header().Set("Location", "/next?hop="+strconv.Itoa(i+1))
			w.WriteHeader(h.status)
			return
		}
		w.WriteHeader(h.status)
		_, _ = w.Write(h.body)
	}))
	defer server.Close()

	session, err := (browser.Client{AnyHost: true}).Open(ctx, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close(context.Background()) }()
	tab, err := bindings.Unwrap(session.NewTab(ctx, "about:blank", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Unwrap(tab.Goto(ctx, server.URL+"/next?hop=0")); err != nil {
		if strings.Contains(err.Error(), "unreachable") {
			t.Logf("TRAP reproduced in replay: %v", err)
			return
		}
		t.Fatalf("goto: %v", err)
	}
	if _, err := session.WaitFor(ctx, tab, 50*time.Millisecond); err != nil {
		if strings.Contains(err.Error(), "unreachable") {
			t.Logf("TRAP reproduced in replay wait: %v", err)
			return
		}
		t.Logf("wait: %v", err)
	}
	text, err := bindings.Unwrap(tab.Text(ctx))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			t.Logf("TIMEOUT before text")
			return
		}
		t.Logf("OK replay goto, text error: %v", err)
		return
	}
	t.Logf("OK replay rendered %d chars", len(text))
}

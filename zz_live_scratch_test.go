package browser_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	browser "github.com/malivvan/browser"
	"github.com/malivvan/browser/bindings"
)

// Scratch harness for the live complete-fetch trap on accounts.google.com.
// Every mode is gated on EIDOS_LIVE_SCRATCH=1 so normal test runs skip it.
//
//	EIDOS_SCRATCH_MODE=plain    drive the live site with the default transport
//	EIDOS_SCRATCH_MODE=capture  same, but record every hop under EIDOS_SCRATCH_SINK
//	EIDOS_SCRATCH_MODE=drop     like capture, but drop/rewrite per env knobs:
//	  EIDOS_SCRATCH_DROP     comma-separated case-insensitive header-name substrings
//	                             to remove from every hop
//	  EIDOS_SCRATCH_KEEP     if set, drop every header whose name does NOT contain
//	                             one of these substrings
//	  EIDOS_SCRATCH_MAXBODY  truncate the body to this many bytes
//	EIDOS_SCRATCH_MODE=replay   re-serve the captured chain from a local server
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
	if os.Getenv("EIDOS_LIVE_SCRATCH") == "" {
		t.Skip("live scratch test")
	}
	mode := os.Getenv("EIDOS_SCRATCH_MODE")
	if mode == "" {
		mode = "plain"
	}
	ctx := t.Context()
	target := "https://accounts.google.com/signup?hl=en"

	client := browser.Client{AnyHost: true}
	if mode == "drop" || mode == "capture" {
		tr := &scratchTransport{base: http.DefaultTransport, tag: mode}
		if drop := os.Getenv("EIDOS_SCRATCH_DROP"); drop != "" {
			tr.drop = strings.Split(drop, ",")
		}
		if keep := os.Getenv("EIDOS_SCRATCH_KEEP"); keep != "" {
			tr.keep = strings.Split(keep, ",")
		}
		if max := os.Getenv("EIDOS_SCRATCH_MAXBODY"); max != "" {
			n, err := strconv.ParseInt(max, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			tr.maxBy = n
		}
		if sink := os.Getenv("EIDOS_SCRATCH_SINK"); sink != "" {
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
	if os.Getenv("EIDOS_LIVE_SCRATCH") == "" {
		t.Skip("live scratch test")
	}
	dir := os.Getenv("EIDOS_SCRATCH_REPLAY_DIR")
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

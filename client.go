package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	browser "github.com/malivvan/browser/bindings"
	"github.com/samyfodil/wazy/component/witgo"
)

// Client renders trusted HTTP and HTTPS pages. Its zero value is ready to use.
type Client struct {
	// Transport performs each permitted HTTP exchange, including asset requests.
	// A nil Transport uses http.DefaultTransport.
	Transport http.RoundTripper
	// AnyHost sends every request to Transport, whatever its host, in place of the permitted hostnames: the
	// network policy is then Transport's alone.
	AnyHost bool
}

// RenderURL captures a trusted URL as a PNG using the default HTTP transport.
// See [Client.RenderURL] for hostname and redirect handling.
func RenderURL(ctx context.Context, address string, width, height uint32, assetHosts ...string) ([]byte, error) {
	return Client{}.RenderURL(ctx, address, width, height, assetHosts...)
}

// RenderURL captures a fresh viewport at address. Only the initial hostname
// and assetHosts may be fetched, including after a redirect. Hostname checks
// permit any port and do not restrict resolved IP addresses. Applications
// accepting untrusted destinations must enforce their network policy in Transport.
func (c Client) RenderURL(ctx context.Context, address string, width, height uint32, assetHosts ...string) ([]byte, error) {
	page, err := url.Parse(address)
	if err != nil || !webURL(page) {
		return nil, fmt.Errorf("expected an HTTPS or HTTP URL")
	}
	return c.render(ctx, "", address, width, height, append([]string{page.Hostname()}, assetHosts...))
}

func webURL(u *url.URL) bool {
	return u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// isomorphicHeaderFromWIT reverses the component's isomorphic encoding: a
// header value is a string whose code points are the wire bytes. Go strings
// hold bytes, so each rune up to U+00FF becomes that byte.
func isomorphicHeaderFromWIT(value string) string {
	ascii := true
	for i := 0; i < len(value); i++ {
		if value[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return value
	}
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		if r <= 0xFF {
			b.WriteByte(byte(r))
		} else {
			// Not produced by the component's isomorphic decoding; keep the
			// rune's UTF-8 bytes rather than splitting it.
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isomorphicHeaderToWIT encodes raw header value bytes in the component's
// isomorphic form: each byte becomes the code point with the same number.
// Passing raw non-ASCII bytes as a Go string would produce invalid UTF-8 for
// the component model string parameter.
func isomorphicHeaderToWIT(value string) string {
	ascii := true
	for i := 0; i < len(value); i++ {
		if value[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return value
	}
	var b strings.Builder
	b.Grow(len(value) * 2)
	for i := 0; i < len(value); i++ {
		b.WriteRune(rune(value[i]))
	}
	return b.String()
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}

func validHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == '\t' {
			continue
		}
		if c < 0x20 || c == 0x7F {
			return false
		}
	}
	return true
}

// responseBodyAlreadyDecoded reports whether a response whose headers still
// carry Content-Encoding actually has an encoded body. A transport may have
// transparently decompressed it without removing the header; handing the
// engine a decoded body with Content-Encoding: gzip makes its decoder fail.
func responseBodyAlreadyDecoded(header http.Header, body []byte) bool {
	values := header.Values("Content-Encoding")
	if len(values) == 0 {
		return false
	}
	var codings []string
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			if coding := strings.ToLower(strings.TrimSpace(part)); coding != "" {
				codings = append(codings, coding)
			}
		}
	}
	if len(codings) == 0 || len(body) == 0 {
		return true
	}
	if len(codings) == 1 {
		switch codings[0] {
		case "gzip", "x-gzip":
			return len(body) < 2 || body[0] != 0x1f || body[1] != 0x8b
		}
	}
	return false
}

// fetchDebug returns the per-process fetch debug sink when
// EIDOS_BROWSER_FETCH_DEBUG names a file, opened lazily and appended to.
var (
	fetchDebugOnce sync.Once
	fetchDebugSink *os.File
)

func fetchDebug() *os.File {
	path := os.Getenv("EIDOS_BROWSER_FETCH_DEBUG")
	if path == "" {
		return nil
	}
	fetchDebugOnce.Do(func() {
		if file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			fetchDebugSink = file
		}
	})
	return fetchDebugSink
}

func (f *pageFetch) exchange(ctx context.Context, data browser.FetchRequest) witgo.Result[browser.FetchResponse, browser.FetchError] {
	start := time.Now()
	outcome, attempts := f.exchangeWithRetry(ctx, data)
	entry := NetworkLogEntry{
		Time:       start,
		Method:     data.Method,
		URL:        data.URL,
		Duration:   time.Since(start),
		DurationMs: time.Since(start).Milliseconds(),
		Attempts:   attempts,
	}
	if outcome.IsErr {
		entry.Error = fetchErrorLabel(outcome.Err)
	} else {
		entry.Status = int(outcome.Ok.Status)
	}
	f.netlog.add(entry)
	return outcome
}

// retryableFetchMethod reports whether a failed exchange may be retried once
// without changing page state: only bodyless/idempotent GET and HEAD.
func retryableFetchMethod(method string) bool {
	return strings.EqualFold(strings.TrimSpace(method), http.MethodGet) ||
		strings.EqualFold(strings.TrimSpace(method), http.MethodHead)
}

func retryableFetchError(err browser.FetchError) bool {
	switch err {
	case browser.FetchErrorDNS, browser.FetchErrorConnect, browser.FetchErrorTLS:
		return true
	default:
		return false
	}
}

// exchangeWithRetry performs one automatic retry for failed idempotent GET/HEAD
// exchanges (the "dial" network-error shape a flaky batchexecute XHR hits).
func (f *pageFetch) exchangeWithRetry(ctx context.Context, data browser.FetchRequest) (witgo.Result[browser.FetchResponse, browser.FetchError], int) {
	outcome := f.exchangeOnce(ctx, data)
	attempts := 1
	if !outcome.IsErr || !retryableFetchMethod(data.Method) || !retryableFetchError(outcome.Err) || ctx.Err() != nil {
		return outcome, attempts
	}
	timer := time.NewTimer(100 * time.Millisecond)
	select {
	case <-ctx.Done():
		timer.Stop()
		return outcome, attempts
	case <-timer.C:
	}
	attempts = 2
	return f.exchangeOnce(ctx, data), attempts
}

func fetchErrorLabel(e browser.FetchError) string {
	switch e {
	case browser.FetchErrorDNS:
		return "dns"
	case browser.FetchErrorConnect:
		return "connect"
	case browser.FetchErrorTLS:
		return "tls"
	case browser.FetchErrorTimeout:
		return "timeout"
	case browser.FetchErrorLimit:
		return "limit"
	case browser.FetchErrorQueueFull:
		return "queue-full"
	case browser.FetchErrorCancelled:
		return "cancelled"
	default:
		return "error"
	}
}

func (f *pageFetch) exchangeOnce(ctx context.Context, data browser.FetchRequest) witgo.Result[browser.FetchResponse, browser.FetchError] {
	failure := witgo.Err[browser.FetchResponse, browser.FetchError]
	if dbg := fetchDebug(); dbg != nil {
		fmt.Fprintf(dbg, "REQ id=%d owner=%d %s %s max=%d headers=%q\n", data.ID, data.Owner, data.Method, data.URL, data.MaxBodyBytes, data.Headers)
	}
	address, err := url.Parse(data.URL)
	if err != nil || !webURL(address) {
		return failure(browser.FetchErrorConnect)
	}
	if !f.anyHost && !slices.ContainsFunc(f.hosts, func(host string) bool { return strings.EqualFold(host, address.Hostname()) }) {
		f.refuse(address.Hostname())
		return failure(browser.FetchErrorConnect)
	}
	ms := uint64(10_000)
	if data.TimeoutMs != nil {
		ms = *data.TimeoutMs
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(min(ms, 10_000))*time.Millisecond)
	defer cancel()

	var body []byte
	if data.Body != nil {
		body = *data.Body
	}
	req, err := http.NewRequestWithContext(ctx, data.Method, address.String(), bytes.NewReader(body))
	if err != nil {
		return failure(browser.FetchErrorConnect)
	}
	for _, header := range data.Headers {
		name := isomorphicHeaderFromWIT(header.Name)
		value := isomorphicHeaderFromWIT(header.Value)
		if !validHeaderName(name) || !validHeaderValue(value) {
			continue
		}
		if !strings.EqualFold(name, "Accept-Encoding") {
			req.Header.Add(name, value)
		}
	}
	res, err := f.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return failure(browser.FetchErrorTimeout)
		}
		return failure(browser.FetchErrorConnect)
	}
	defer res.Body.Close()
	if res.StatusCode < 100 || res.StatusCode > 999 {
		return failure(browser.FetchErrorConnect)
	}
	capacity := int64(min(data.MaxBodyBytes, 16<<20))
	content, err := io.ReadAll(io.LimitReader(res.Body, capacity+1))
	if err != nil {
		return failure(browser.FetchErrorConnect)
	}
	if int64(len(content)) > capacity {
		return failure(browser.FetchErrorLimit)
	}
	dropEncoding := res.Uncompressed || responseBodyAlreadyDecoded(res.Header, content)
	const (
		maxResponseHeaderCount = 512
		maxResponseHeaderValue = 64 << 10
		maxResponseHeaderBytes = 1 << 20
	)
	var headers []browser.Header
	headerBytes := 0
	for name, values := range res.Header {
		if !validHeaderName(name) {
			continue
		}
		if dropEncoding && (strings.EqualFold(name, "Content-Encoding") ||
			strings.EqualFold(name, "Content-Length") ||
			strings.EqualFold(name, "Transfer-Encoding")) {
			continue
		}
		for _, value := range values {
			if len(headers) >= maxResponseHeaderCount || len(value) > maxResponseHeaderValue ||
				headerBytes+len(name)+len(value) > maxResponseHeaderBytes {
				break
			}
			if !validHeaderValue(value) {
				continue
			}
			headerBytes += len(name) + len(value)
			headers = append(headers, browser.Header{Name: name, Value: isomorphicHeaderToWIT(value)})
		}
	}
	if dbg := fetchDebug(); dbg != nil {
		fmt.Fprintf(dbg, "RES id=%d status=%d http2=%v headers=%q body=%d head=%x enc=%v\n",
			data.ID, res.StatusCode, res.ProtoMajor == 2, headers, len(content), content[:min(len(content), 24)], res.Header.Values("Content-Encoding"))
	}
	return witgo.Ok[browser.FetchResponse, browser.FetchError](browser.FetchResponse{
		Status:  uint16(res.StatusCode),
		Http2:   res.ProtoMajor == 2,
		Headers: headers,
		Body:    content,
	})
}

const documentOrigin = "https://render.invalid/"

// RenderHTML renders a self-contained document to a PNG. External requests
// are declined. The caller can set an earlier deadline on ctx.
func RenderHTML(ctx context.Context, html string, width, height uint32) ([]byte, error) {
	return Client{}.render(ctx, html, "", width, height, nil)
}

func (c Client) render(ctx context.Context, html, address string, width, height uint32, hosts []string) ([]byte, error) {
	if width == 0 || height == 0 || uint64(width)*uint64(height) > 16_000_000 {
		return nil, fmt.Errorf("invalid screenshot dimensions %dx%d", width, height)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	session, err := c.Open(ctx, hosts...)
	if err != nil {
		return nil, err
	}
	defer session.Close(context.Background())
	tab, err := browser.Unwrap(session.NewTab(ctx, documentOrigin, ""))
	if err != nil {
		return nil, err
	}
	if _, err := browser.Unwrap(tab.SetViewport(ctx, width, height)); err != nil {
		return nil, err
	}
	if address != "" {
		_, err = browser.Unwrap(tab.Goto(ctx, address))
	} else {
		_, err = browser.Unwrap(tab.Mount(ctx, documentOrigin, html))
	}
	if err != nil {
		return nil, err
	}
	// Offline snapshots capture the current document before future timers fire.
	if address == "" {
		_, err = session.wait(ctx, tab, 0, false)
	} else {
		err = session.Wait(ctx, tab)
	}
	if err != nil {
		return nil, err
	}
	if address != "" {
		res, err := tab.LastResponse(ctx)
		if err != nil {
			return nil, err
		}
		if res == nil {
			return nil, fmt.Errorf("navigation did not load %s", address)
		}
		if res.Status >= 400 {
			return nil, fmt.Errorf("navigation returned HTTP %d", res.Status)
		}
	}
	data, err := browser.Unwrap(tab.Screenshot(ctx, browser.ScreenshotRequest{Width: width, Height: height, Format: browser.ScreenshotFormatPng()}))
	if err != nil {
		return nil, err
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode TinyBrowser PNG: %w", err)
	}
	if config.Width != int(width) || config.Height != int(height) {
		return nil, fmt.Errorf("TinyBrowser rendered %dx%d, expected %dx%d", config.Width, config.Height, width, height)
	}
	return data, nil
}

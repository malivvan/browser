package browser

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	browser "github.com/malivvan/browser/bindings"
)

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

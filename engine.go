package browser

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	browser "github.com/malivvan/browser/bindings"
	"github.com/samyfodil/wazy"
	"github.com/samyfodil/wazy/imports/wasip2"
)

type fetchStatus uint8

const (
	fetchQueued fetchStatus = iota + 1
	fetchActive
	fetchDone
	fetchCancelled
)

type pageFetch struct {
	hosts   []string
	anyHost bool     // every host is permitted: Client.AnyHost
	refused []string // hostnames asked for and not among hosts, each once, until Session.Refused takes them
	pending []browser.FetchRequest
	states  map[uint64]fetchStatus // guards against duplicate starts and completions
	client  http.Client
	prompt  func(context.Context, uint64, browser.PromptKind, string, *string) (browser.PromptOutcome, error)
	netlog  networkLog
}

func (f *pageFetch) StartFetch(_ context.Context, req browser.FetchRequest) (bool, error) {
	if len(f.hosts) == 0 && !f.anyHost {
		if address, err := url.Parse(req.URL); err == nil {
			f.refuse(address.Hostname())
		}
		return false, nil
	}
	if len(f.pending) >= 256 {
		return false, nil
	}
	if f.states == nil {
		f.states = make(map[uint64]fetchStatus)
	}
	if _, seen := f.states[req.ID]; seen {
		// The component never reuses an id; a repeated start is refused rather
		// than queued a second time and completed twice.
		return false, nil
	}
	f.pending = append(f.pending, req)
	f.states[req.ID] = fetchQueued
	return true, nil
}

func (f *pageFetch) CancelFetch(_ context.Context, id uint64) error {
	f.pending = slices.DeleteFunc(f.pending, func(req browser.FetchRequest) bool { return req.ID == id })
	if f.states == nil {
		return nil
	}
	if f.states[id] == fetchActive {
		// The exchange was already taken from the queue; keep the tombstone so
		// the wait loop does not complete it when the exchange returns.
		f.states[id] = fetchCancelled
	} else {
		delete(f.states, id)
	}
	return nil
}

// pop removes the next queued request for owner, skipping cancelled requests.
func (f *pageFetch) pop(owner uint64) (browser.FetchRequest, bool) {
	for {
		i := f.next(owner)
		if i < 0 {
			return browser.FetchRequest{}, false
		}
		req := f.pending[i]
		f.pending = slices.Delete(f.pending, i, i+1)
		if f.states == nil {
			f.states = make(map[uint64]fetchStatus)
		}
		switch f.states[req.ID] {
		case fetchCancelled, fetchDone:
			continue
		}
		f.states[req.ID] = fetchActive
		return req, true
	}
}

// finish marks id complete and reports whether its outcome may be delivered.
// A cancelled or already delivered id is not completed again.
func (f *pageFetch) finish(id uint64) bool {
	if f.states == nil {
		f.states = make(map[uint64]fetchStatus)
	}
	if f.states[id] != fetchActive {
		// Unknown, still queued, cancelled, or already completed ids are never
		// completed again: the component must see each id exactly once.
		return false
	}
	f.states[id] = fetchDone
	if len(f.states) > 4096 {
		for key, status := range f.states {
			if status == fetchDone || status == fetchCancelled {
				delete(f.states, key)
			}
		}
	}
	return true
}

func (f *pageFetch) UserPrompt(ctx context.Context, frame uint64, kind browser.PromptKind, message string, value *string) (browser.PromptOutcome, error) {
	if f.prompt != nil {
		return f.prompt(ctx, frame, kind, message, value)
	}
	return browser.PromptOutcomeDismissed(), nil
}

// refuse remembers a hostname a request was refused for. The list is bounded: a session nobody asks keeps few.
func (f *pageFetch) refuse(host string) {
	if host != "" && len(f.refused) < 64 && !slices.Contains(f.refused, host) {
		f.refused = append(f.refused, host)
	}
}

func (f *pageFetch) next(owner uint64) int {
	return slices.IndexFunc(f.pending, func(req browser.FetchRequest) bool { return req.Owner == owner })
}

// Session owns an embedded engine and its tabs and contexts. Serialize calls on
// one session, including Close. Independent sessions can be used concurrently.
type Session struct {
	browser.Engine
	instance *browser.Browser
	runtime  wazy.Runtime
	host     *pageFetch
}

// Open starts a fresh engine. Without hostnames, and without c.AnyHost, the
// session is offline. Each supplied hostname permits HTTP and HTTPS on any port
// through c.Transport.
func (c Client) Open(ctx context.Context, hosts ...string) (*Session, error) {
	host := &pageFetch{
		hosts:   slices.Clone(hosts),
		anyHost: c.AnyHost,
		client: http.Client{
			Transport:     c.Transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	// The component declares no memory maximum, so the runtime clamp is the
	// effective ceiling. 4096 pages (256 MB) starve the DOM/layout engine on
	// large real-world pages (accounts.google.com/signup, ~100k+ nodes) and it
	// panics inside complete-fetch; 16384 pages (1 GB) keeps the reserve
	// generous while still bounding a runaway instance.
	r := wazy.NewRuntimeWithConfig(ctx, wazy.NewRuntimeConfig().WithMemoryLimitPages(65536).WithCompilationCache(compiled))
	b, err := browser.Instantiate(ctx, r, wasm, browser.Imports{Host: host}, wasip2.With(wasip2.Config{})...)
	if err != nil {
		r.Close(context.Background())
		return nil, err
	}
	return &Session{Engine: b.Engine(), instance: b, runtime: r, host: host}, nil
}

// SetPromptHandler sets the synchronous handler for alert, confirm, and prompt.
// A nil handler dismisses dialogs. The handler must not reenter the session.
// It runs within an engine turn, whose context a caller's end does not cancel,
// so it bounds its own wait.
func (s *Session) SetPromptHandler(handler func(context.Context, uint64, browser.PromptKind, string, *string) (browser.PromptOutcome, error)) {
	s.host.prompt = handler
}

// Refused returns the hostnames this session's pages asked for and were refused, because they are not among
// those the session was opened with, and forgets them. A page whose image or script is missing may name its host
// here.
func (s *Session) Refused() []string {
	refused := s.host.refused
	s.host.refused = nil
	return refused
}

// NetworkLog returns a copy of the session's recent HTTP exchanges, oldest
// first: URL, method, status, duration and error. It never exposes bodies or
// headers.
func (s *Session) NetworkLog() []NetworkLogEntry {
	if s == nil || s.host == nil {
		return nil
	}
	return s.host.netlog.snapshot()
}

// Close releases all remaining tabs, contexts, and the runtime.
func (s *Session) Close(ctx context.Context) error {
	return errors.Join(s.instance.Close(ctx), s.runtime.Close(ctx))
}

// Wait advances a tab from this session, completing its network requests and
// running ready page tasks. It returns when the tab is idle or only future
// timers remain after a short settling period. A page still working after 30s
// is [ErrBusy]: the tab is as far as it got, and another Wait takes it further.
func (s *Session) Wait(ctx context.Context, tab browser.Tab) error {
	_, err := s.wait(ctx, tab, 2*time.Second, false)
	return err
}

// ErrBusy is Wait's error for a page that was still working at its limit.
var ErrBusy = errors.New("TinyBrowser: the page is still working after 30s")

// WaitFor advances a tab as Wait does, for as long as settle while the page
// still has timers to run. It reports whether the tab went idle: an idle page
// has no request or timer left, so it changes only on new input. ctx's end
// stops it between the engine's turns: a turn begun, and a request the page
// made, finish, so the session can be used again.
func (s *Session) WaitFor(ctx context.Context, tab browser.Tab, settle time.Duration) (idle bool, err error) {
	return s.wait(ctx, tab, settle, true)
}

// wait advances tab. A detached wait runs each engine turn and each request on a context ctx's end does not cancel,
// and checks ctx between them; any other runs them on ctx.
func (s *Session) wait(ctx context.Context, tab browser.Tab, timers time.Duration, detached bool) (idle bool, err error) {
	if !s.Owns(tab) {
		return false, errors.New("TinyBrowser: tab belongs to a different session")
	}
	// The limit and ctx are checked between the engine's turns, each of which the engine bounds itself. A detached
	// turn runs on turn, which ctx's end does not cut short: the engine does not run again after a turn ended part
	// way.
	turn := ctx
	if detached {
		turn = context.WithoutCancel(ctx)
	}
	busy := time.Now().Add(30 * time.Second)
	owner, err := tab.Owner(turn)
	if err != nil {
		return false, err
	}
	settle := time.Now().Add(timers)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if time.Now().After(busy) {
			return false, ErrBusy
		}
		if req, ok := s.host.pop(owner); ok {
			outcome := s.host.exchange(turn, req)
			if s.host.finish(req.ID) {
				// A completion is part of the turn already begun: an ended turn
				// must still deliver it or the engine keeps the exchange open.
				if _, err := s.CompleteFetch(context.WithoutCancel(turn), req.ID, outcome); err != nil {
					return false, err
				}
			}
		}
		delay, err := tab.Step(turn)
		if err != nil {
			return false, err
		}
		if s.host.next(owner) >= 0 {
			continue
		}
		if delay == nil || (*delay > 0 && time.Now().After(settle)) {
			return delay == nil, nil
		}
		if *delay > 0 {
			timer := time.NewTimer(time.Duration(min(*delay, 50)) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return false, ctx.Err()
			case <-timer.C:
			}
		}
	}
}

// networkLogCapacity bounds one session's recorded exchanges. Failed requests
// are the interesting ones, but a bounded ring keeps memory flat on pages that
// make thousands of background XHRs.
const networkLogCapacity = 128

// NetworkLogEntry is one HTTP exchange the host performed for a page.
type NetworkLogEntry struct {
	Time       time.Time     `json:"time"`
	Method     string        `json:"method"`
	URL        string        `json:"url"`
	Status     int           `json:"status"`
	Duration   time.Duration `json:"duration"`
	DurationMs int64         `json:"durationMs"`
	Attempts   int           `json:"attempts,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// networkLog is a fixed-size ring buffer of exchanges, safe for concurrent use.
type networkLog struct {
	mu      sync.Mutex
	entries [networkLogCapacity]NetworkLogEntry
	count   int
	next    int
}

func (l *networkLog) add(entry NetworkLogEntry) {
	l.mu.Lock()
	l.entries[l.next] = entry
	l.next = (l.next + 1) % networkLogCapacity
	if l.count < networkLogCapacity {
		l.count++
	}
	l.mu.Unlock()
}

// snapshot returns the recorded entries oldest first.
func (l *networkLog) snapshot() []NetworkLogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.count == 0 {
		return nil
	}
	out := make([]NetworkLogEntry, 0, l.count)
	start := l.next - l.count
	if start < 0 {
		start += networkLogCapacity
	}
	for i := 0; i < l.count; i++ {
		out = append(out, l.entries[(start+i)%networkLogCapacity])
	}
	return out
}

// Recover runs fn and turns any panic into an ordinary error. Tool bodies and
// transport calls are wrapped with it so a panic in the WASM engine or the
// transport never crashes the process.
func Recover(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("browser: unexpected failure: %v", r)
		}
	}()
	return fn()
}

// RecoverValue is Recover for a function returning a value.
func RecoverValue[T any](fn func() (T, error)) (value T, err error) {
	defer func() {
		if r := recover(); r != nil {
			var zero T
			value = zero
			err = fmt.Errorf("browser: unexpected failure: %v", r)
		}
	}()
	return fn()
}

// recoverPanic returns the recovered panic value as an error without a deferred
// recover, for callers that already own a defer. It is otherwise a no-op.
func recoverPanic(r any) error {
	if r == nil {
		return nil
	}
	return fmt.Errorf("browser: unexpected failure: %v", r)
}

// isEngineTrap reports whether err is a WebAssembly trap from the engine (a
// Rust panic manifests as wasm `unreachable`). A trap can leave the instance
// half-alive: its state is inconsistent and every later page renders empty
// even though simple probes may still answer, so the session must be reset.
func isEngineTrap(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"wasm error",
		"wasm trap",
		"wasm `unreachable`",
		"unreachable instruction executed",
		"out of bounds memory access",
		"tinybrowser:browser/engine@",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// RetryableBrowserTool reports whether a browser tool is a read-only or
// navigation operation that may be retried on a transient failure. Mutating
// actions (click, type, fill, select, secret fill) are never auto-retried.
func RetryableBrowserTool(name string) bool {
	switch name {
	case "browser_navigate", "browser_snapshot", "browser_extract", "browser_screenshot", "browser_find", "browser_wait", "browser_wait_for":
		return true
	default:
		return false
	}
}

//go:embed tinybrowser.wasm
var wasm []byte

// compiled holds the engine's compiled code, shared across every runtime of
// the process. A file-backed cache is used when the user cache directory is
// writable so a restart (or a later session after the previous one closed) can
// load the compiled engine instead of recompiling it.
var compiled = newCompilationCache()

func newCompilationCache() wazy.CompilationCache {
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		if cache, err := wazy.NewCompilationCacheWithDir(filepath.Join(dir, "malivvan-browser", "wazy")); err == nil {
			return cache
		}
	}
	return wazy.NewCompilationCache()
}

package captcha

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskTypeMapping(t *testing.T) {
	cases := map[ChallengeType]string{
		TypeRecaptchaV2: "ReCaptchaV2TaskProxyLess",
		TypeRecaptchaV3: "ReCaptchaV3TaskProxyLess",
		TypeHcaptcha:    "HCaptchaTaskProxyLess",
		TypeTurnstile:   "AntiTurnstileTaskProxyLess",
		TypeAwsWAF:      "AntiAwsWafTask",
		TypeDataDome:    "DataDomeSliderTask",
		TypeGeeTest:     "GeeTestTaskProxyLess",
		TypeImageToText: "ImageToTextTask",
		TypeVision:      "VisionEngineTask",
	}
	req := SolveRequest{
		WebsiteURL:  "https://example.test/login",
		WebsiteKey:  "site-key",
		Proxy:       "socks5://127.0.0.1:1080",
		UserAgent:   "Mozilla/5.0 Test",
		PageHTML:    "<html></html>",
		ImageBase64: "aGVsbG8=",
		Metadata:    map[string]string{"pageAction": "login"},
	}
	for typ, want := range cases {
		if got := TaskTypeFor(typ); got != want {
			t.Errorf("TaskTypeFor(%s) = %q, want %q", typ, got, want)
		}
		req.Type = typ
		task := buildCapSolverTask(want, req)
		raw, err := json.Marshal(task)
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded["type"] != want {
			t.Errorf("%s task type = %v", typ, decoded["type"])
		}
		if decoded["websiteURL"] != req.WebsiteURL || decoded["websiteKey"] != req.WebsiteKey {
			t.Errorf("%s website fields = %v", typ, decoded)
		}
		if decoded["userAgent"] != req.UserAgent || decoded["proxy"] != req.Proxy {
			t.Errorf("%s alignment fields = %v", typ, decoded)
		}
	}
	if SupportsTask(ChallengeType("nope")) {
		t.Fatal("unsupported type reported as supported")
	}
}

func TestPollingReadyThenProcessing(t *testing.T) {
	var creates, polls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/createTask" {
			atomic.AddInt32(&creates, 1)
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":"task-1"}`))
			return
		}
		if r.URL.Path == "/getTaskResult" {
			n := atomic.AddInt32(&polls, 1)
			if n < 2 {
				_, _ = w.Write([]byte(`{"errorId":0,"status":"processing","taskId":"task-1"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errorId":0,"status":"ready","taskId":"task-1","solution":{"gRecaptchaResponse":"tok-123"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	solver := NewCapSolver(Config{APIKey: "CAP-test", BaseURL: server.URL, PollInterval: time.Millisecond, DefaultTimeout: 2 * time.Second})
	result, err := solver.Solve(context.Background(), SolveRequest{Type: TypeRecaptchaV2, WebsiteURL: "https://x.test", WebsiteKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Token != "tok-123" || result.TaskType != "ReCaptchaV2TaskProxyLess" {
		t.Fatalf("result = %+v", result)
	}
	if atomic.LoadInt32(&creates) != 1 || atomic.LoadInt32(&polls) < 2 {
		t.Fatalf("creates=%d polls=%d", creates, polls)
	}
}

func TestRateLimitBacksOff(t *testing.T) {
	var creates int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/createTask":
			n := atomic.AddInt32(&creates, 1)
			if n == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"errorId":1,"errorCode":"ERROR_RATE_LIMIT","errorDescription":"slow down"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":"task-2"}`))
		case "/getTaskResult":
			_, _ = w.Write([]byte(`{"errorId":0,"status":"ready","solution":{"gRecaptchaResponse":"tok-ratelimit"}}`))
		}
	}))
	defer server.Close()
	solver := NewCapSolver(Config{APIKey: "CAP-test", BaseURL: server.URL, PollInterval: time.Millisecond, DefaultTimeout: 2 * time.Second})
	result, err := solver.Solve(context.Background(), SolveRequest{Type: TypeTurnstile, WebsiteURL: "https://x.test", WebsiteKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Token != "tok-ratelimit" {
		t.Fatalf("result = %+v", result)
	}
	if atomic.LoadInt32(&creates) < 2 {
		t.Fatalf("create attempts = %d, want retry after rate limit", creates)
	}
}

func TestInvalidTaskDataFailsFast(t *testing.T) {
	var requests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		_, _ = w.Write([]byte(`{"errorId":1,"errorCode":"ERROR_INVALID_TASK_DATA","errorDescription":"bad task"}`))
	}))
	defer server.Close()
	solver := NewCapSolver(Config{APIKey: "CAP-test", BaseURL: server.URL, PollInterval: time.Millisecond, DefaultTimeout: time.Second})
	_, err := solver.Solve(context.Background(), SolveRequest{Type: TypeRecaptchaV2, WebsiteURL: "https://x.test", WebsiteKey: ""})
	if err == nil || !strings.Contains(err.Error(), "ERROR_INVALID_TASK_DATA") {
		t.Fatalf("err = %v", err)
	}
	if atomic.LoadInt32(&requests) != 1 {
		t.Fatalf("requests = %d, want fail fast (1)", requests)
	}
}

func TestReadyOnCreateUsesInlineSolutionWithoutPolling(t *testing.T) {
	var creates, polls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/createTask":
			atomic.AddInt32(&creates, 1)
			_, _ = w.Write([]byte(`{"errorId":0,"status":"ready","taskId":"task-img","solution":{"text":"abc123"}}`))
		case "/getTaskResult":
			atomic.AddInt32(&polls, 1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorId":1,"errorCode":"ERROR_TASK_NOT_FOUND","errorDescription":"task data has expired"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	solver := NewCapSolver(Config{APIKey: "CAP-test", BaseURL: server.URL, PollInterval: time.Millisecond, DefaultTimeout: time.Second})
	result, err := solver.Solve(context.Background(), SolveRequest{
		Type:        TypeImageToText,
		ImageBase64: "aGVsbG8=",
		MIMEType:    "image/png",
	})
	if err != nil {
		t.Fatalf("Solve error = %v", err)
	}
	if result.Text != "abc123" {
		t.Fatalf("result.Text = %q, want abc123", result.Text)
	}
	if atomic.LoadInt32(&creates) != 1 {
		t.Fatalf("creates = %d, want 1", creates)
	}
	if atomic.LoadInt32(&polls) != 0 {
		t.Fatalf("polls = %d, want 0 (a ready-on-create task must not be polled)", polls)
	}
}

func TestHTTP400TaskNotFoundIsClassifiedAndNotRetried(t *testing.T) {
	var polls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/createTask":
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":"task-expired"}`))
		case "/getTaskResult":
			atomic.AddInt32(&polls, 1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorId":1,"errorCode":"ERROR_TASK_NOT_FOUND","errorDescription":"task data has expired"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	solver := NewCapSolver(Config{APIKey: "CAP-test", BaseURL: server.URL, PollInterval: time.Millisecond, DefaultTimeout: time.Second})
	_, err := solver.Solve(context.Background(), SolveRequest{Type: TypeRecaptchaV2, WebsiteURL: "https://x.test", WebsiteKey: "k"})
	if err == nil {
		t.Fatal("expected an error")
	}
	var solverErr *SolverError
	if !errors.As(err, &solverErr) || solverErr.Code != "ERROR_TASK_NOT_FOUND" {
		t.Fatalf("err = %v, want a *SolverError with code ERROR_TASK_NOT_FOUND", err)
	}
	if strings.Contains(err.Error(), "ERROR_SERVICE_UNAVAILABLE") {
		t.Fatalf("error was misclassified as SERVICE_UNAVAILABLE: %v", err)
	}
	if atomic.LoadInt32(&polls) != 1 {
		t.Fatalf("polls = %d, want 1 (task-not-found must not retry)", polls)
	}
}

func TestTimeoutCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/createTask" {
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":"task-slow"}`))
			return
		}
		_, _ = w.Write([]byte(`{"errorId":0,"status":"processing"}`))
	}))
	defer server.Close()
	solver := NewCapSolver(Config{APIKey: "CAP-test", BaseURL: server.URL, PollInterval: 5 * time.Millisecond, DefaultTimeout: 40 * time.Millisecond})
	start := time.Now()
	_, err := solver.Solve(context.Background(), SolveRequest{Type: TypeRecaptchaV2, WebsiteURL: "https://x.test", WebsiteKey: "k"})
	if err == nil {
		t.Fatal("expected timeout")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
}

func TestCapsolverDoesNotUseTheBrowserTransport(t *testing.T) {
	solver := NewCapSolver(Config{APIKey: "CAP-test", BaseURL: "http://127.0.0.1:9", PollInterval: time.Millisecond})
	if solver.HTTPClient == nil {
		t.Fatal("CapSolver must own its HTTP client")
	}
	if solver.HTTPClient.Transport != nil {
		t.Fatalf("CapSolver client must not share a browser transport: %#v", solver.HTTPClient.Transport)
	}
	if solver.HTTPClient.Timeout != 30*time.Second {
		t.Fatalf("CapSolver client timeout = %v", solver.HTTPClient.Timeout)
	}
}

func TestDetectRecaptchaV2(t *testing.T) {
	info := DetectDOM(`<div id="g-recaptcha" data-sitekey="abc"></div><script src="https://www.google.com/recaptcha/api.js"></script>`)
	if !info.Detected || info.Type != TypeRecaptchaV2 || info.Confidence <= 0 {
		t.Fatalf("info = %+v", info)
	}
}

func TestDetectRecaptchaV3(t *testing.T) {
	info := DetectDOM(`<script>grecaptcha.ready(() => grecaptcha.execute('k', {action:'login'}))</script>`)
	if !info.Detected || info.Type != TypeRecaptchaV3 {
		t.Fatalf("info = %+v", info)
	}
}

func TestDetectTurnstile(t *testing.T) {
	info := DetectDOM(`<div class="cf-turnstile" data-sitekey="k"></div>`)
	if !info.Detected || info.Type != TypeTurnstile {
		t.Fatalf("info = %+v", info)
	}
}

func TestDetectHcaptcha(t *testing.T) {
	info := DetectDOM(`<script src="https://js.hcaptcha.com/1/api.js"></script><div class="h-captcha"></div>`)
	if !info.Detected || info.Type != TypeHcaptcha {
		t.Fatalf("info = %+v", info)
	}
}

func TestDetectAwsWaf(t *testing.T) {
	info := DetectNetwork(403, `{"token":"aws-waf-token"}`)
	if !info.Detected || info.Type != TypeAwsWAF {
		t.Fatalf("network info = %+v", info)
	}
	dom := DetectDOM(`<script src="https://abc.token.awswaf.com/challenge.js"></script>`)
	if !dom.Detected || dom.Type != TypeAwsWAF {
		t.Fatalf("dom info = %+v", dom)
	}
}

func TestDetectDataDome(t *testing.T) {
	info := DetectNetwork(403, `<html>datadome challenge</html>`)
	if !info.Detected || info.Type != TypeDataDome {
		t.Fatalf("info = %+v", info)
	}
}

func TestDetectCleanPage(t *testing.T) {
	info := DetectDOM(`<!doctype html><html><body><h1>Hello</h1><p>plain page</p></body></html>`)
	if info.Detected || info.Confidence != 0 {
		t.Fatalf("clean page detected: %+v", info)
	}
	text := DetectText("nothing here", []string{"Link", "Heading"})
	if text.Detected {
		t.Fatalf("clean text detected: %+v", text)
	}
}

type fakeProbe struct {
	html   string
	text   string
	names  []string
	status int
}

func (f fakeProbe) OuterHTML(context.Context) (string, error) { return f.html, nil }
func (f fakeProbe) PageText(context.Context) (string, error)  { return f.text, nil }
func (f fakeProbe) AxNames(context.Context) ([]string, error) { return f.names, nil }
func (f fakeProbe) LastStatus(context.Context) int            { return f.status }

func TestDetectCombinesProbes(t *testing.T) {
	info, err := Detect(context.Background(), fakeProbe{html: `<div id="g-recaptcha" data-sitekey="x"></div>`, text: "Please verify you are human", names: []string{"I'm not a robot"}})
	if err != nil {
		t.Fatal(err)
	}
	if !info.Detected || len(info.Evidence) == 0 {
		t.Fatalf("info = %+v", info)
	}
}

type fakeTarget struct {
	evalScript string
	reloads    int
	cookies    []string
	clicks     [][2]float64
	evalResult string
}

func (f *fakeTarget) Evaluate(_ context.Context, source string) (string, error) {
	f.evalScript = source
	if f.evalResult != "" {
		return f.evalResult, nil
	}
	return "injected", nil
}
func (f *fakeTarget) Reload(context.Context) error { f.reloads++; return nil }
func (f *fakeTarget) AddCookieHeader(_ context.Context, cookie string) error {
	f.cookies = append(f.cookies, cookie)
	return nil
}
func (f *fakeTarget) PointerClick(_ context.Context, x, y float64) error {
	f.clicks = append(f.clicks, [2]float64{x, y})
	return nil
}

func TestInjectSetsResponseFieldAndDispatchesEvents(t *testing.T) {
	target := &fakeTarget{}
	ok, err := InjectToken(context.Background(), target, TypeTurnstile, "solved-token")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	for _, want := range []string{"cf-turnstile-response", "input", "change", "solved-token", "data-callback"} {
		if !strings.Contains(target.evalScript, want) {
			t.Errorf("injection script missing %q:\n%s", want, target.evalScript)
		}
	}
}

func TestInjectMissingFieldReturnsFalse(t *testing.T) {
	target := &fakeTarget{evalResult: "missing"}
	ok, err := InjectToken(context.Background(), target, TypeRecaptchaV2, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("missing field reported as injected")
	}
}

func TestInjectCookieChallenges(t *testing.T) {
	target := &fakeTarget{}
	if err := InjectCookie(context.Background(), target, "aws-waf-token=abc; Path=/"); err != nil {
		t.Fatal(err)
	}
	if len(target.cookies) != 1 || target.reloads != 1 {
		t.Fatalf("cookies=%v reloads=%d", target.cookies, target.reloads)
	}
	if err := InjectPointer(context.Background(), target, [][2]float64{{1, 2}, {3, 4}}); err != nil {
		t.Fatal(err)
	}
	if len(target.clicks) != 2 {
		t.Fatalf("clicks = %v", target.clicks)
	}
}

func TestPerSessionBudgetStopsSolves(t *testing.T) {
	budget := NewBudget(2, 0, 0)
	if err := budget.Allow("session", "page"); err != nil {
		t.Fatal(err)
	}
	budget.Record("session", "page")
	if err := budget.Allow("session", "page"); err != nil {
		t.Fatal(err)
	}
	budget.Record("session", "page")
	if err := budget.Allow("session", "page"); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("err = %v, want budget exhausted", err)
	}
	if s, p := budget.Counts("session", "page"); s != 2 || p != 2 {
		t.Fatalf("counts = %d,%d", s, p)
	}
}

func TestPerPageBudgetStopsSolves(t *testing.T) {
	budget := NewBudget(0, 1, 0)
	budget.Record("session", "https://one.test/page")
	if err := budget.Allow("other-session", "https://one.test/page"); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("same page err = %v, want exhausted", err)
	}
	if err := budget.Allow("other-session", "https://two.test/page"); err != nil {
		t.Fatalf("different page err = %v", err)
	}
}

func TestRedactToken(t *testing.T) {
	if got := RedactToken("1234567890abcdef"); got != "1234…cdef" {
		t.Errorf("RedactToken = %q", got)
	}
	if got := RedactToken("short"); got != "…" {
		t.Errorf("RedactToken short = %q", got)
	}
}

var _ = fmt.Sprintf

func TestDetectImageCaptcha(t *testing.T) {
	info := DetectDOM(`<!doctype html><html><body>
<img class="captcha-img" src="/captcha.png" width="120" height="40">
<input name="captcha" placeholder="Enter the code">
</body></html>`)
	if !info.Detected || info.Type != TypeImageToText {
		t.Fatalf("info = %+v, want image_to_text", info)
	}
	joined := strings.Join(info.Evidence, ",")
	if !strings.Contains(joined, "captcha-image") || !strings.Contains(joined, "captcha-input") {
		t.Errorf("evidence = %v", info.Evidence)
	}
}

func TestDetectVisionPuzzle(t *testing.T) {
	info := DetectDOM(`<!doctype html><html><body>
<p>Select all images with traffic lights</p>
<img class="challenge-image" src="/grid.png">
</body></html>`)
	if !info.Detected || info.Type != TypeVision {
		t.Fatalf("info = %+v, want vision", info)
	}
}

func TestImageTaskPayloadAndAnswerExtraction(t *testing.T) {
	single := buildCapSolverTask(TaskTypeFor(TypeImageToText), SolveRequest{
		Type:        TypeImageToText,
		ImageBase64: "AAAA",
		Module:      "common",
	})
	if single["type"] != "ImageToTextTask" || single["body"] != "AAAA" || single["module"] != "common" {
		t.Errorf("image_to_text task = %#v", single)
	}
	if _, hasImage := single["image"]; hasImage {
		t.Errorf("image_to_text task unexpectedly has image field: %#v", single)
	}
	vision := buildCapSolverTask(TaskTypeFor(TypeVision), SolveRequest{
		Type:        TypeVision,
		ImageBase64: "AAAA",
		Images:      []string{"AAAA", "BBBB"},
		Question:    "select all traffic lights",
		Module:      "grid",
	})
	if vision["type"] != "VisionEngineTask" || vision["image"] != "AAAA" || vision["question"] != "select all traffic lights" || vision["module"] != "grid" {
		t.Errorf("vision task = %#v", vision)
	}
	images, _ := vision["images"].([]string)
	if len(images) != 2 || images[1] != "BBBB" {
		t.Errorf("vision images = %#v", vision["images"])
	}

	// The provider solution's text/answers/userAgent are extracted.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/createTask" {
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":"t1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"errorId":0,"status":"ready","solution":{"text":"ZXCV","answers":["ZXCV","ASDF"],"userAgent":"UA-1"}}`))
	}))
	defer server.Close()
	solver := NewCapSolver(Config{APIKey: "CAP-test", BaseURL: server.URL, PollInterval: time.Millisecond, DefaultTimeout: time.Second})
	result, err := solver.Solve(context.Background(), SolveRequest{Type: TypeImageToText, ImageBase64: "AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "ZXCV" || result.Token != "ZXCV" || result.UserAgent != "UA-1" {
		t.Errorf("result = %+v", result)
	}
	if len(result.Answers) != 2 || result.Answers[1] != "ASDF" {
		t.Errorf("answers = %v", result.Answers)
	}
}

func TestInjectTokenWithSelectorUsesExplicitAndImageFields(t *testing.T) {
	target := &fakeTarget{}
	ok, err := InjectTokenWithSelector(context.Background(), target, TypeImageToText, "7K9Q", "#answer")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	for _, want := range []string{"#answer", "data-captcha-input", "captcha", "7K9Q", "input", "change"} {
		if !strings.Contains(target.evalScript, want) {
			t.Errorf("injection script missing %q:\n%s", want, target.evalScript)
		}
	}
}

func TestInjectReplaysGrecaptchaStoreCallbacks(t *testing.T) {
	target := &fakeTarget{evalResult: "injected"}
	ok, err := InjectToken(context.Background(), target, TypeRecaptchaV2, "solved-token")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	for _, want := range []string{"___grecaptcha_cfg", "clients", "callback", "solved-token"} {
		if !strings.Contains(target.evalScript, want) {
			t.Errorf("script missing %q: %s", want, target.evalScript)
		}
	}
}

type fakeSolver struct {
	name     string
	supports map[ChallengeType]bool
	err      error
	result   SolveResult
	called   bool
}

func (f *fakeSolver) Name() string { return f.name }
func (f *fakeSolver) Supports(t ChallengeType) bool {
	return f.supports[t]
}
func (f *fakeSolver) Solve(_ context.Context, req SolveRequest) (SolveResult, error) {
	f.called = true
	if f.err != nil {
		return SolveResult{}, f.err
	}
	return f.result, nil
}

func TestRegistryDispatch(t *testing.T) {
	var nilRegistry *Registry
	nilRegistry.Register(&fakeSolver{})
	if nilRegistry.SolverFor(TypeTurnstile) != nil {
		t.Error("nil registry should have no solvers")
	}

	registry := NewRegistry()
	registry.Register(nil)
	first := &fakeSolver{name: "first", supports: map[ChallengeType]bool{TypeTurnstile: true}}
	second := &fakeSolver{name: "second", supports: map[ChallengeType]bool{TypeTurnstile: true, TypeHcaptcha: true}}
	registry.Register(first)
	registry.Register(second)

	if got := registry.SolverFor(TypeTurnstile); got != first {
		t.Errorf("SolverFor should prefer registration order, got %v", got)
	}
	if got := registry.SolverFor(TypeHcaptcha); got != second {
		t.Errorf("SolverFor hcaptcha = %v", got)
	}
	if got := registry.SolverFor(TypeRecaptchaV2); got != nil {
		t.Errorf("SolverFor unsupported = %v", got)
	}

	result, err := registry.Solve(context.Background(), SolveRequest{Type: TypeTurnstile})
	if err != nil {
		t.Fatal(err)
	}
	if result.Solver != "first" || !first.called {
		t.Errorf("Solve result = %+v", result)
	}

	if _, err := registry.Solve(context.Background(), SolveRequest{Type: TypeVision}); err == nil {
		t.Error("unsupported type should error")
	}

	failing := &fakeSolver{name: "failing", supports: map[ChallengeType]bool{TypeVision: true}, err: errors.New("provider down")}
	registry.Register(failing)
	if _, err := registry.Solve(context.Background(), SolveRequest{Type: TypeVision}); err == nil {
		t.Error("solver error should propagate")
	}
}

func TestSolverErrorClassification(t *testing.T) {
	cases := []struct {
		code string
		want struct{ backoff, retry bool }
	}{
		{"ERROR_RATE_LIMIT", struct{ backoff, retry bool }{true, false}},
		{"ERROR_SERVICE_UNAVAILABLE", struct{ backoff, retry bool }{false, true}},
		{"ERROR_INVALID_TASK_DATA", struct{ backoff, retry bool }{false, false}},
		{"ERROR_SOMETHING", struct{ backoff, retry bool }{false, false}},
	}
	for _, tc := range cases {
		err := classifyProviderError(tc.code, "")
		if err.Backoff != tc.want.backoff || err.Retry != tc.want.retry {
			t.Errorf("classifyProviderError(%q) = %+v", tc.code, err)
		}
		if err.Message != tc.code {
			t.Errorf("empty message should fall back to code, got %q", err.Message)
		}
		if IsRateLimit(err) != tc.want.backoff {
			t.Errorf("IsRateLimit(%q) mismatch", tc.code)
		}
	}
	if IsRateLimit(errors.New("other")) {
		t.Error("plain error is not a rate limit")
	}
	if text := (&SolverError{Code: "E", Message: "m"}).Error(); text != "captcha provider E: m" {
		t.Errorf("SolverError with code = %q", text)
	}
	if text := (&SolverError{Message: "m"}).Error(); text != "captcha provider: m" {
		t.Errorf("SolverError without code = %q", text)
	}
}

func TestBudgetEstimateAndRedact(t *testing.T) {
	budget := NewBudget(2, 1, 0)
	if err := budget.Allow("s", "p"); err != nil {
		t.Fatal(err)
	}
	budget.Record("s", "p")
	if err := budget.Allow("s", "p"); err != ErrBudgetExhausted {
		t.Errorf("per-page exhaustion = %v", err)
	}
	budget.Record("s", "p2")
	if err := budget.Allow("s", "p3"); err != ErrBudgetExhausted {
		t.Errorf("per-session exhaustion = %v", err)
	}
	if session, page := budget.Counts("s", "p"); session != 2 || page != 1 {
		t.Errorf("Counts = %d,%d", session, page)
	}
	limited := NewBudget(0, 0, time.Hour)
	if err := limited.Allow("s", "p"); err != nil {
		t.Fatal(err)
	}
	limited.Record("s", "p")
	if err := limited.Allow("s", "p"); err != ErrBudgetExhausted {
		t.Errorf("interval check = %v", err)
	}
	var nilBudget *Budget
	nilBudget.Record("s", "p")
	if err := nilBudget.Allow("s", "p"); err != nil {
		t.Errorf("nil budget Allow = %v", err)
	}
	if s, p := nilBudget.Counts("s", "p"); s != 0 || p != 0 {
		t.Errorf("nil budget Counts = %d,%d", s, p)
	}

	for _, typ := range []ChallengeType{TypeRecaptchaV2, TypeRecaptchaV3, TypeHcaptcha, TypeTurnstile, TypeAwsWAF, TypeDataDome, TypeGeeTest, TypeImageToText, TypeVision} {
		if cost := EstimatedCost(typ); cost.Estimated <= 0 || cost.Currency != "USD" {
			t.Errorf("EstimatedCost(%s) = %+v", typ, cost)
		}
	}
	if cost := EstimatedCost("unknown"); cost.Estimated != 0 {
		t.Errorf("unknown cost = %+v", cost)
	}

	if got := RedactToken(""); got != "" {
		t.Errorf("RedactToken empty = %q", got)
	}
	if got := RedactToken("short"); got != "…" {
		t.Errorf("RedactToken short = %q", got)
	}
	token := "abcdefghijklmnop"
	redacted := RedactToken(token)
	if !strings.HasPrefix(redacted, "abcd") || !strings.HasSuffix(redacted, "mnop") || strings.Contains(redacted, "efgh") {
		t.Errorf("RedactToken = %q", redacted)
	}
}

func TestInjectHelpersAndSelectors(t *testing.T) {
	if NeedsCookie(TypeAwsWAF) != true || NeedsCookie(TypeDataDome) != true || NeedsCookie(TypeTurnstile) {
		t.Error("NeedsCookie wrong")
	}
	for _, typ := range []ChallengeType{TypeTurnstile, TypeHcaptcha, TypeRecaptchaV2, TypeRecaptchaV3, TypeImageToText, TypeVision, "other"} {
		if selectors := tokenFieldSelectors(typ); len(selectors) == 0 {
			t.Errorf("tokenFieldSelectors(%s) is empty", typ)
		}
		withExtra := tokenFieldSelectorsWith(typ, " #custom ")
		if withExtra[0] != "#custom" {
			t.Errorf("tokenFieldSelectorsWith(%s) = %v", typ, withExtra)
		}
	}
	if got := tokenFieldSelectorsWith(TypeTurnstile, "   "); got[0] != tokenFieldSelectors(TypeTurnstile)[0] {
		t.Errorf("blank extra selector should be ignored: %v", got)
	}
	if err := InjectCookie(context.Background(), nil, "a=b"); err == nil {
		t.Error("nil target should fail")
	}
	if err := InjectPointer(context.Background(), nil, [][2]float64{{1, 2}}); err == nil {
		t.Error("nil target should fail")
	}
}

package captcha

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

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

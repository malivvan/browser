// Package captcha holds the host side of CAPTCHA handling: side-effect-free
// detection, a solver registry with a hidden CapSolver provider, token/cookie
// injection and per-session/per-page budgets. The agent sees one browser_captcha
// tool; no API key, task type or raw CapSolver payload is part of its schema.

package captcha

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ChallengeType names a detected CAPTCHA family.
type ChallengeType string

const (
	TypeRecaptchaV2 ChallengeType = "recaptcha_v2"
	TypeRecaptchaV3 ChallengeType = "recaptcha_v3"
	TypeHcaptcha    ChallengeType = "hcaptcha"
	TypeTurnstile   ChallengeType = "turnstile"
	TypeAwsWAF      ChallengeType = "aws_waf"
	TypeDataDome    ChallengeType = "datadome"
	TypeGeeTest     ChallengeType = "geetest"
	TypeImageToText ChallengeType = "image_to_text"
	TypeVision      ChallengeType = "vision"
)

// ChallengeInfo is one detection result.
type ChallengeInfo struct {
	Type       ChallengeType `json:"type,omitempty"`
	Detected   bool          `json:"detected"`
	Confidence float64       `json:"confidence,omitempty"`
	Evidence   []string      `json:"evidence,omitempty"`
}

// SolveRequest is what a solver needs to solve one detected challenge.
type SolveRequest struct {
	Type        ChallengeType
	WebsiteURL  string
	WebsiteKey  string
	Proxy       string
	UserAgent   string
	PageHTML    string
	ImageBase64 string
	// Images carries every captcha image for grid/vision puzzles; ImageBase64
	// stays the single-image compatibility field.
	Images   []string
	MIMEType string
	// Question and Module pass an image/vision puzzle's prompt and provider
	// module (for example a 3x3 image grid module).
	Question string
	Module   string
	Metadata map[string]string
}

// SolveResult is a solver's answer.
type SolveResult struct {
	Solver        string         `json:"solver,omitempty"`
	TaskType      string         `json:"taskType,omitempty"`
	Token         string         `json:"token,omitempty"`
	Text          string         `json:"text,omitempty"`
	Answers       []string       `json:"answers,omitempty"`
	Cookie        string         `json:"cookie,omitempty"`
	UserAgent     string         `json:"userAgent,omitempty"`
	Solution      map[string]any `json:"solution,omitempty"`
	EstimatedCost float64        `json:"estimatedCost,omitempty"`
	Currency      string         `json:"currency,omitempty"`
}

// Cost is an estimated provider cost for one solve.
type Cost struct {
	Currency  string  `json:"currency"`
	Estimated float64 `json:"estimated"`
}

// Solver is one provider behind the registry.
type Solver interface {
	Name() string
	Supports(t ChallengeType) bool
	Solve(ctx context.Context, req SolveRequest) (SolveResult, error)
}

// Config configures the hidden CapSolver provider. Solving is enabled iff
// APIKey is non-empty.
type Config struct {
	APIKey           string
	DefaultTimeout   time.Duration
	PollInterval     time.Duration
	PerSessionBudget int
	PerPageBudget    int
	MinSolveInterval time.Duration
	BaseURL          string
}

// Errors returned by the captcha surface.
var (
	ErrNotConfigured   = errors.New("captcha solving is not configured")
	ErrBudgetExhausted = errors.New("captcha solve budget exhausted")
	ErrRateLimited     = errors.New("captcha provider rate limit")
)

// Registry maps challenge types to the solver that handles them.
type Registry struct {
	solvers []Solver
}

// NewRegistry builds an empty registry.
func NewRegistry() *Registry { return &Registry{} }

// Register adds a solver; order is preference order.
func (r *Registry) Register(solver Solver) {
	if r == nil || solver == nil {
		return
	}
	r.solvers = append(r.solvers, solver)
}

// SolverFor returns the first registered solver that supports t.
func (r *Registry) SolverFor(t ChallengeType) Solver {
	if r == nil {
		return nil
	}
	for _, solver := range r.solvers {
		if solver.Supports(t) {
			return solver
		}
	}
	return nil
}

// Solve dispatches to the solver for req.Type.
func (r *Registry) Solve(ctx context.Context, req SolveRequest) (SolveResult, error) {
	solver := r.SolverFor(req.Type)
	if solver == nil {
		return SolveResult{}, fmt.Errorf("no captcha solver supports %q", req.Type)
	}
	result, err := solver.Solve(ctx, req)
	if err != nil {
		return SolveResult{}, err
	}
	result.Solver = solver.Name()
	return result, nil
}

// TaskTypeFor maps a challenge type to the CapSolver task type.
func TaskTypeFor(t ChallengeType) string {
	switch t {
	case TypeRecaptchaV2:
		return "ReCaptchaV2TaskProxyLess"
	case TypeRecaptchaV3:
		return "ReCaptchaV3TaskProxyLess"
	case TypeHcaptcha:
		return "HCaptchaTaskProxyLess"
	case TypeTurnstile:
		return "AntiTurnstileTaskProxyLess"
	case TypeAwsWAF:
		return "AntiAwsWafTask"
	case TypeDataDome:
		return "DataDomeSliderTask"
	case TypeGeeTest:
		return "GeeTestTaskProxyLess"
	case TypeImageToText:
		return "ImageToTextTask"
	case TypeVision:
		return "VisionEngineTask"
	default:
		return ""
	}
}

// SupportsTask reports whether the CapSolver adapter knows a type.
func SupportsTask(t ChallengeType) bool { return TaskTypeFor(t) != "" }

// SolverError is a provider failure with its CapSolver error code.
type SolverError struct {
	Code    string
	Message string
	Retry   bool
	Backoff bool
}

func (e *SolverError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("captcha provider %s: %s", e.Code, e.Message)
	}
	return "captcha provider: " + e.Message
}

// classifyProviderError maps CapSolver error codes to retry/delay semantics.
func classifyProviderError(code, message string) *SolverError {
	err := &SolverError{Code: strings.TrimSpace(code), Message: strings.TrimSpace(message)}
	switch {
	case strings.Contains(err.Code, "RATE_LIMIT"):
		err.Backoff = true
	case strings.Contains(err.Code, "SERVICE_UNAVAILABLE"):
		err.Retry = true
	case strings.Contains(err.Code, "INVALID_TASK_DATA"), strings.Contains(err.Code, "TASK_NOT_FOUND"), strings.Contains(err.Code, "ZERO_BALANCE"):
		// fail fast
	default:
		err.Retry = false
	}
	if err.Message == "" {
		err.Message = err.Code
	}
	return err
}

// IsRateLimit reports whether err is a provider rate-limit refusal.
func IsRateLimit(err error) bool {
	var solverErr *SolverError
	if errors.As(err, &solverErr) {
		return solverErr.Backoff
	}
	return false
}

// Budget bounds how many solves one session and one page may spend, and
// enforces a minimum interval between solves.
type Budget struct {
	mu           sync.Mutex
	perSession   int
	perPage      int
	minInterval  time.Duration
	sessionCount map[string]int
	pageCount    map[string]int
	lastSolve    map[string]time.Time
}

// NewBudget builds a budget. A non-positive limit means unlimited at that
// layer; a non-positive interval disables the interval check.
func NewBudget(perSession, perPage int, minInterval time.Duration) *Budget {
	return &Budget{
		perSession:   perSession,
		perPage:      perPage,
		minInterval:  minInterval,
		sessionCount: map[string]int{},
		pageCount:    map[string]int{},
		lastSolve:    map[string]time.Time{},
	}
}

// Allow reports whether a solve is permitted for the session/page pair.
func (b *Budget) Allow(sessionKey, pageKey string) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.perSession > 0 && b.sessionCount[sessionKey] >= b.perSession {
		return ErrBudgetExhausted
	}
	if b.perPage > 0 && b.pageCount[pageKey] >= b.perPage {
		return ErrBudgetExhausted
	}
	if b.minInterval > 0 {
		if last, ok := b.lastSolve[sessionKey]; ok && time.Since(last) < b.minInterval {
			return ErrBudgetExhausted
		}
	}
	return nil
}

// Record spends one solve for the session/page pair.
func (b *Budget) Record(sessionKey, pageKey string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sessionCount[sessionKey]++
	b.pageCount[pageKey]++
	b.lastSolve[sessionKey] = time.Now()
}

// Counts returns the session and page solve counts.
func (b *Budget) Counts(sessionKey, pageKey string) (session, page int) {
	if b == nil {
		return 0, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessionCount[sessionKey], b.pageCount[pageKey]
}

// EstimatedCost returns the provider cost estimate for one challenge type.
func EstimatedCost(t ChallengeType) Cost {
	switch t {
	case TypeRecaptchaV2:
		return Cost{Currency: "USD", Estimated: 0.001}
	case TypeRecaptchaV3:
		return Cost{Currency: "USD", Estimated: 0.002}
	case TypeHcaptcha:
		return Cost{Currency: "USD", Estimated: 0.001}
	case TypeTurnstile:
		return Cost{Currency: "USD", Estimated: 0.001}
	case TypeAwsWAF:
		return Cost{Currency: "USD", Estimated: 0.002}
	case TypeDataDome:
		return Cost{Currency: "USD", Estimated: 0.002}
	case TypeGeeTest:
		return Cost{Currency: "USD", Estimated: 0.001}
	case TypeImageToText:
		return Cost{Currency: "USD", Estimated: 0.0002}
	case TypeVision:
		return Cost{Currency: "USD", Estimated: 0.001}
	default:
		return Cost{Currency: "USD", Estimated: 0}
	}
}

// RedactToken keeps a token's first and last four characters for logs.
func RedactToken(token string) string {
	if len(token) <= 8 {
		if token == "" {
			return ""
		}
		return "…"
	}
	return token[:4] + "…" + token[len(token)-4:]
}

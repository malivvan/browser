// Package captcha holds the host side of CAPTCHA handling: side-effect-free
// detection, a solver registry with a hidden CapSolver provider, token/cookie
// injection and per-session/per-page budgets. The agent sees one browser_captcha
// tool; no API key, task type or raw CapSolver payload is part of its schema.
package captcha

import (
	"context"
	"errors"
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

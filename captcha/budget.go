package captcha

import (
	"sync"
	"time"
)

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

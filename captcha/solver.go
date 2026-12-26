package captcha

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

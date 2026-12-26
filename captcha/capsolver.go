package captcha

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"time"

	capsolver "github.com/capsolver/capsolver-go"
)

const defaultCapSolverBaseURL = "https://api.capsolver.com"

// CapSolver is the hidden provider adapter. It uses its own HTTP client (never
// the browser profile transport): solver traffic needs no TLS fingerprint and
// must not share the browser's cookie jar.
type CapSolver struct {
	APIKey       string
	BaseURL      string
	HTTPClient   *http.Client
	PollInterval time.Duration
	Timeout      time.Duration
	MaxRetries   int
}

// NewCapSolver builds the adapter from config. An empty APIKey disables it.
func NewCapSolver(cfg Config) *CapSolver {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = strings.TrimSpace(os.Getenv("CAPSOLVER_API_HOST"))
	}
	if base == "" {
		base = defaultCapSolverBaseURL
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = time.Second
	}
	timeout := cfg.DefaultTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &CapSolver{
		APIKey:       strings.TrimSpace(cfg.APIKey),
		BaseURL:      strings.TrimRight(base, "/"),
		HTTPClient:   &http.Client{Timeout: 30 * time.Second},
		PollInterval: poll,
		Timeout:      timeout,
		MaxRetries:   3,
	}
}

// Name implements Solver.
func (c *CapSolver) Name() string { return "capsolver" }

// Supports implements Solver.
func (c *CapSolver) Supports(t ChallengeType) bool { return SupportsTask(t) }

// Solve creates one CapSolver task, polls it to completion and returns the
// solution. It enforces user-agent alignment (the page's actual UA is passed)
// and proxy alignment (the page's proxy is passed when one is configured).
func (c *CapSolver) Solve(ctx context.Context, req SolveRequest) (SolveResult, error) {
	if c == nil || strings.TrimSpace(c.APIKey) == "" {
		return SolveResult{}, ErrNotConfigured
	}
	taskType := TaskTypeFor(req.Type)
	if taskType == "" {
		return SolveResult{}, fmt.Errorf("unsupported captcha type %q", req.Type)
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	task := buildCapSolverTask(taskType, req)
	created, err := c.createTask(callCtx, task)
	if err != nil {
		return SolveResult{}, err
	}
	// CapSolver can answer createTask already ready (image/vision tasks are
	// solved in place). Calling getTaskResult for such a task returns
	// ERROR_TASK_NOT_FOUND ("task data has expired"), so take the inline
	// solution instead of polling.
	if strings.EqualFold(created.Status, "ready") {
		return solutionToResult(created, taskType, req.Type), nil
	}
	response, err := c.pollTask(callCtx, created.TaskId)
	if err != nil {
		return SolveResult{}, err
	}
	return solutionToResult(response, taskType, req.Type), nil
}

func buildCapSolverTask(taskType string, req SolveRequest) map[string]any {
	task := map[string]any{"type": taskType}
	if req.WebsiteURL != "" {
		task["websiteURL"] = req.WebsiteURL
	}
	if req.WebsiteKey != "" {
		task["websiteKey"] = req.WebsiteKey
	}
	if req.UserAgent != "" {
		task["userAgent"] = req.UserAgent
	}
	if req.Proxy != "" {
		task["proxy"] = req.Proxy
	}
	if req.PageHTML != "" {
		task["html"] = req.PageHTML
	}
	images := append([]string(nil), req.Images...)
	if req.ImageBase64 != "" {
		if len(images) == 0 {
			images = []string{req.ImageBase64}
		} else if images[0] != req.ImageBase64 {
			images = append([]string{req.ImageBase64}, images...)
		}
	}
	if len(images) > 0 {
		if req.Type == TypeVision {
			task["image"] = images[0]
			if len(images) > 1 {
				task["images"] = images
			}
		} else {
			task["body"] = images[0]
			if len(images) > 1 {
				task["images"] = images
			}
		}
	}
	if strings.TrimSpace(req.Module) != "" {
		task["module"] = strings.TrimSpace(req.Module)
	}
	if strings.TrimSpace(req.Question) != "" {
		task["question"] = strings.TrimSpace(req.Question)
	}
	for key, value := range req.Metadata {
		if value != "" {
			task[key] = value
		}
	}
	if req.Type == TypeRecaptchaV3 {
		if _, ok := task["pageAction"]; !ok {
			task["pageAction"] = "verify"
		}
	}
	if req.Type == TypeGeeTest {
		if _, ok := task["captchaId"]; !ok {
			task["captchaId"] = req.WebsiteKey
		}
	}
	return task
}

type capSolverRequest struct {
	ClientKey string         `json:"clientKey"`
	Task      map[string]any `json:"task,omitempty"`
	TaskID    string         `json:"taskId,omitempty"`
}

func (c *CapSolver) post(ctx context.Context, path string, body capSolverRequest) (*capsolver.CapSolverResponse, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	// CapSolver carries business errors in the JSON body, sometimes with a
	// non-2xx HTTP status (e.g. HTTP 400 ERROR_TASK_NOT_FOUND). Read the body
	// first so the real errorCode is classified and the retry policy applies to
	// it, never to a generic service-unavailable guess.
	var parsed capsolver.CapSolverResponse
	parseErr := json.Unmarshal(data, &parsed)
	if parseErr == nil && (parsed.ErrorId != 0 || strings.TrimSpace(parsed.ErrorCode) != "") {
		return nil, classifyProviderError(parsed.ErrorCode, parsed.ErrorDescription)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, classifyProviderError("ERROR_RATE_LIMIT", "HTTP 429")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, classifyProviderError("ERROR_SERVICE_UNAVAILABLE", fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data))))
	}
	if parseErr != nil {
		return nil, fmt.Errorf("captcha provider response: %w", parseErr)
	}
	return &parsed, nil
}

func (c *CapSolver) createTask(ctx context.Context, task map[string]any) (*capsolver.CapSolverResponse, error) {
	var lastErr error
	attempts := c.MaxRetries
	if attempts <= 0 {
		attempts = 1
	}
	for attempt := 0; attempt < attempts; attempt++ {
		resp, err := c.post(ctx, "/createTask", capSolverRequest{ClientKey: c.APIKey, Task: task})
		if err == nil {
			// A ready response is already solved (image/vision tasks) and may
			// carry no taskId; return it for Solve to use directly.
			if strings.EqualFold(resp.Status, "ready") {
				return resp, nil
			}
			if resp.TaskId == "" {
				return nil, errors.New("captcha provider returned no taskId")
			}
			return resp, nil
		}
		lastErr = err
		if !shouldRetryProvider(err) || ctx.Err() != nil {
			return nil, err
		}
		if err := sleepBackoff(ctx, attempt, c.PollInterval); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (c *CapSolver) pollTask(ctx context.Context, taskID string) (*capsolver.CapSolverResponse, error) {
	poll := c.PollInterval
	if poll <= 0 {
		poll = time.Second
	}
	attempts := 0
	for {
		resp, err := c.post(ctx, "/getTaskResult", capSolverRequest{ClientKey: c.APIKey, TaskID: taskID})
		if err != nil {
			if shouldRetryProvider(err) && ctx.Err() == nil && attempts < 6 {
				attempts++
				if err := sleepBackoff(ctx, attempts, poll); err != nil {
					return nil, err
				}
				continue
			}
			return nil, err
		}
		if strings.EqualFold(resp.Status, "ready") {
			return resp, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func shouldRetryProvider(err error) bool {
	var solverErr *SolverError
	if errors.As(err, &solverErr) {
		return solverErr.Retry || solverErr.Backoff
	}
	return false
}

func sleepBackoff(ctx context.Context, attempt int, base time.Duration) error {
	if base <= 0 {
		base = 50 * time.Millisecond
	}
	delay := base << min(attempt, 4)
	if attempt > 0 {
		// Small deterministic-ish jitter for service-unavailable retries.
		delay += time.Duration(rand.Int63n(int64(base)))
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func solutionToResult(resp *capsolver.CapSolverResponse, taskType string, challenge ChallengeType) SolveResult {
	result := SolveResult{TaskType: taskType}
	cost := EstimatedCost(challenge)
	result.EstimatedCost = cost.Estimated
	result.Currency = cost.Currency
	if resp == nil {
		return result
	}
	if resp.Solution != nil {
		raw, err := json.Marshal(resp.Solution)
		if err == nil {
			var fields map[string]any
			if json.Unmarshal(raw, &fields) == nil {
				result.Solution = fields
				for _, key := range []string{"gRecaptchaResponse", "token"} {
					if token, ok := fields[key].(string); ok && token != "" {
						result.Token = token
					}
				}
				if text, ok := fields["text"].(string); ok && text != "" {
					result.Text = text
					if result.Token == "" {
						result.Token = text
					}
				}
				if answers, ok := fields["answers"].([]any); ok {
					for _, item := range answers {
						if text, ok := item.(string); ok && text != "" {
							result.Answers = append(result.Answers, text)
						}
					}
				}
				if userAgent, ok := fields["userAgent"].(string); ok && userAgent != "" {
					result.UserAgent = userAgent
				}
				if cookie, ok := fields["cookie"].(string); ok && cookie != "" {
					result.Cookie = cookie
				}
				if cookies, ok := fields["cookies"].(map[string]any); ok && result.Cookie == "" {
					var parts []string
					for name, value := range cookies {
						if text, ok := value.(string); ok {
							parts = append(parts, name+"="+text)
						}
					}
					result.Cookie = strings.Join(parts, "; ")
				}
			}
		}
	}
	return result
}

// Balance fetches the provider account balance (for operator visibility). It
// is never called on the solve path.
func (c *CapSolver) Balance(ctx context.Context) (float64, error) {
	if c == nil || c.APIKey == "" {
		return 0, ErrNotConfigured
	}
	resp, err := c.post(ctx, "/getBalance", capSolverRequest{ClientKey: c.APIKey})
	if err != nil {
		return 0, err
	}
	return float64(resp.Balance), nil
}

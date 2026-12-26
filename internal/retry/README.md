# internal/retry

The transient-failure rules and capped backoff around the browser driver's
outbound reads (see `RetryRead` in `page_ops.go`).

- `Status(code)` — 408, 429 and 5xx are transient; other 4xx are configuration
  or caller errors.
- `Text(message)` — matches gateway outage wording (`503 Service Unavailable`,
  `upstream_unavailable`, `briefly unavailable`, `retry shortly`, `server_error`,
  rate limits, dropped connections) while leaving permanent refusals alone.
- `Error(err)` — applies the text rule to a transport error, excluding caller
  cancellation and deterministic failures (certificate verification, NXDOMAIN,
  proxy CONNECT authentication).
- `Delay(attempt, base, max)` and `Sleep(ctx, delay)` — deterministic exponential
  backoff that respects the caller's context.

Each caller loops with its own bounded attempt count.

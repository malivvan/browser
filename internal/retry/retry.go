// Package retry holds the transient-failure rules and capped backoff shared by
// the driver's outbound reads (see RetryRead in page.go): the same "briefly
// unavailable" shapes that a network layer sees (429/5xx status, an
// upstream_unavailable code, a rate-limit notice, a dropped connection) are
// worth another attempt; a 4xx auth/config refusal is not, and a caller's own
// cancellation is never retried.
//
//   - Status(code) classifies 408, 429 and 5xx as transient; other 4xx are
//     configuration or caller errors.
//   - Text(message) matches gateway outage wording (503 Service Unavailable,
//     upstream_unavailable, briefly unavailable, retry shortly, server_error,
//     rate limits, dropped connections) while leaving permanent refusals alone.
//   - Error(err) applies the text rule to a transport error, excluding caller
//     cancellation and deterministic failures (certificate verification,
//     NXDOMAIN, proxy CONNECT authentication).
//   - Delay(attempt, base, max) and Sleep(ctx, delay) are a deterministic
//     exponential backoff that respects the caller's context.
//
// Each caller loops with its own bounded attempt count.
package retry

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"regexp"
	"strings"
	"time"
)

// Default backoff bounds. The first retry waits BaseDelay, each later one
// doubles, capped at MaxDelay. The schedule is deterministic (one companion
// process, no fleet to synchronize).
const (
	DefaultAttempts  = 3
	DefaultBaseDelay = 250 * time.Millisecond
	DefaultMaxDelay  = 2 * time.Second
)

// statusInText matches an HTTP status code that a gateway put in an error
// string (for example `POST "…": 503 Service Unavailable` or `"status":503`).
var statusInText = regexp.MustCompile(`\b(?:408|429|500|502|503|504|529)\b`)

// transientPhrases are the provider messages that name a temporary unavailability
// rather than a permanent refusal. Matching is case-insensitive.
var transientPhrases = []string{
	"service unavailable",
	"bad gateway",
	"gateway timeout",
	"too many requests",
	"rate limit",
	"rate-limit",
	"rate limited",
	"upstream_unavailable",
	"briefly unavailable",
	"temporarily unavailable",
	"retry shortly",
	"overloaded",
	"server_error",
	"server error",
	"internal server error",
	"request timeout",
	"temporarily overloaded",
	"connection reset",
	"connection refused",
	"connection closed",
	"connection was reset",
	"connection was closed",
	"connection failed",
	"connection error",
	"network error",
	"failed to fetch",
	"load failed",
	"broken pipe",
	"unexpected eof",
	"unexpected end",
	"stream error",
	"stream terminated",
	"stream disconnected",
	"i/o timeout",
	"timeout awaiting response headers",
	"timed out",
	"dial tcp",
	"no route to host",
	"temporary failure",
	"socket",
	"econn",
	"err_",
}

// Status reports whether an HTTP status code is transient: request timeout,
// rate limit, or any server-side 5xx. Other 4xx codes are caller/config
// problems that a retry cannot fix.
func Status(code int) bool {
	return code == 408 || code == 429 || (code >= 500 && code <= 599)
}

// Text reports whether an error message describes a transient availability
// shortfall. It is a shape match, not a closed enumeration: providers word
// their gateway outages differently.
func Text(message string) bool {
	text := strings.ToLower(strings.TrimSpace(message))
	if text == "" {
		return false
	}
	for _, phrase := range transientPhrases {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return statusInText.MatchString(text)
}

// Error reports whether err is worth another attempt. Caller cancellation and
// deterministic transport failures (certificate verification, a name that
// definitely does not exist, a rejected proxy CONNECT) are not transient;
// everything else that looks like a network or availability shortfall is.
func Error(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if permanentTransportError(err) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, net.ErrClosed) {
		return true
	}
	return Text(err.Error())
}

// permanentTransportError reports a transport failure that re-sending the same
// request cannot change: a certificate rejection, NXDOMAIN, or a proxy CONNECT
// refused with an authentication challenge.
func permanentTransportError(err error) bool {
	var verifyErr *tls.CertificateVerificationError
	if errors.As(err, &verifyErr) {
		return true
	}
	var certInvalid x509.CertificateInvalidError
	if errors.As(err, &certInvalid) {
		return true
	}
	var unknownAuth x509.UnknownAuthorityError
	if errors.As(err, &unknownAuth) {
		return true
	}
	var hostnameErr x509.HostnameError
	if errors.As(err, &hostnameErr) {
		return true
	}
	var systemRoots x509.SystemRootsError
	if errors.As(err, &systemRoots) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "proxy authentication required")
}

// Delay returns the wait before retry attempt n (1-based): base, 2*base,
// 4*base… capped at max. A non-positive max leaves the last computed delay
// uncapped; a non-positive base gives no delay.
func Delay(attempt int, base, max time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	if attempt < 1 {
		attempt = 1
	}
	d := base
	for i := 1; i < attempt; i++ {
		if max > 0 && d >= max {
			return max
		}
		if d > (1<<62)/2 {
			break
		}
		d *= 2
	}
	if max > 0 && d > max {
		return max
	}
	return d
}

// Sleep waits for d or until ctx is done, returning the context's error in the
// second case.
func Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

package retry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestStatusClassifiesTransientAndPermanent(t *testing.T) {
	for _, code := range []int{408, 429, 500, 502, 503, 504, 529} {
		if !Status(code) {
			t.Errorf("Status(%d) = false, want transient", code)
		}
	}
	for _, code := range []int{400, 401, 403, 404, 422} {
		if Status(code) {
			t.Errorf("Status(%d) = true, want permanent", code)
		}
	}
}

func TestTextRecognisesBrieflyUnavailableResponses(t *testing.T) {
	transient := []string{
		`POST "https://api.openuncensored.com/v1/chat/completions": 503 Service Unavailable {"message":"The router is briefly unavailable. Retry shortly.","type":"server_error","param":null,"code":"upstream_unavailable","request_id":"proxy_3a3d9d29"}`,
		`{"type":"server_error","code":"upstream_unavailable","message":"briefly unavailable"}`,
		`provider answered 429 Too Many Requests`,
		`HTTP 502: bad gateway`,
		`connection reset by peer`,
		`unexpected EOF while reading stream`,
		`rate limited by the provider`,
	}
	for _, message := range transient {
		if !Text(message) {
			t.Errorf("Text(%q) = false, want transient", message)
		}
	}
	permanent := []string{
		`HTTP 400: bad request`,
		`401 Unauthorized: invalid api key`,
		`404 Not Found`,
		`the model sent nothing for 45s; the turn was cancelled (the bound is modelStallTimeout)`,
		``,
	}
	for _, message := range permanent {
		if Text(message) {
			t.Errorf("Text(%q) = true, want permanent", message)
		}
	}
}

func TestErrorLeavesDeterministicAndCancelledFailuresAlone(t *testing.T) {
	if Error(nil) {
		t.Fatal("Error(nil) = true")
	}
	if Error(context.Canceled) {
		t.Fatal("a cancelled call was classified transient")
	}
	if Error(&net.DNSError{Err: "no such host", Name: "nowhere.invalid", IsNotFound: true}) {
		t.Fatal("NXDOMAIN was classified transient")
	}
	if Error(errors.New("tls: failed to verify certificate")) {
		t.Fatal("a certificate failure was classified transient")
	}
	if !Error(fmt.Errorf("dial tcp: connection refused")) {
		t.Fatal("connection refused was not classified transient")
	}
	var timeout net.Error = timeoutError{}
	if !Error(timeout) {
		t.Fatal("a network timeout was not classified transient")
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "network is unreachable" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestDelayGrowsExponentiallyAndCaps(t *testing.T) {
	base := 100 * time.Millisecond
	max := 500 * time.Millisecond
	if got := Delay(1, base, max); got != base {
		t.Errorf("Delay(1) = %v, want %v", got, base)
	}
	if got := Delay(2, base, max); got != 2*base {
		t.Errorf("Delay(2) = %v, want %v", got, 2*base)
	}
	if got := Delay(3, base, max); got != 4*base {
		t.Errorf("Delay(3) = %v, want %v", got, 4*base)
	}
	if got := Delay(4, base, max); got != max {
		t.Errorf("Delay(4) = %v, want cap %v", got, max)
	}
	if got := Delay(2, 0, max); got != 0 {
		t.Errorf("zero base delay = %v, want 0", got)
	}
}

func TestSleepHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Sleep(ctx, time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("Sleep on cancelled ctx = %v, want context.Canceled", err)
	}
	if err := Sleep(context.Background(), 0); err != nil {
		t.Errorf("Sleep(0) = %v", err)
	}
}

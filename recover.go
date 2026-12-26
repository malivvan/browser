package browser

import (
	"fmt"
	"strings"
)

// Recover runs fn and turns any panic into an ordinary error. Tool bodies and
// transport calls are wrapped with it so a panic in the WASM engine or the
// transport never crashes the process.
func Recover(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("browser: unexpected failure: %v", r)
		}
	}()
	return fn()
}

// RecoverValue is Recover for a function returning a value.
func RecoverValue[T any](fn func() (T, error)) (value T, err error) {
	defer func() {
		if r := recover(); r != nil {
			var zero T
			value = zero
			err = fmt.Errorf("browser: unexpected failure: %v", r)
		}
	}()
	return fn()
}

// recoverPanic returns the recovered panic value as an error without a deferred
// recover, for callers that already own a defer. It is otherwise a no-op.
func recoverPanic(r any) error {
	if r == nil {
		return nil
	}
	return fmt.Errorf("browser: unexpected failure: %v", r)
}

// isEngineTrap reports whether err is a WebAssembly trap from the engine (a
// Rust panic manifests as wasm `unreachable`). A trap can leave the instance
// half-alive: its state is inconsistent and every later page renders empty
// even though simple probes may still answer, so the session must be reset.
func isEngineTrap(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"wasm error",
		"wasm trap",
		"wasm `unreachable`",
		"unreachable instruction executed",
		"out of bounds memory access",
		"tinybrowser:browser/engine@",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// RetryableBrowserTool reports whether a browser tool is a read-only or
// navigation operation that may be retried on a transient failure. Mutating
// actions (click, type, fill, select, secret fill) are never auto-retried.
func RetryableBrowserTool(name string) bool {
	switch name {
	case "browser_navigate", "browser_snapshot", "browser_extract", "browser_screenshot", "browser_find", "browser_wait", "browser_wait_for":
		return true
	default:
		return false
	}
}

package browser

import (
	"os"
	"testing"
)

// requireFull skips slow tests that drive the embedded wasm engine unless
// EIDOS_FULL_TESTS=1. CI sets the variable; plain `go test ./...` stays fast.
func requireFull(t *testing.T) {
	t.Helper()
	if os.Getenv("EIDOS_FULL_TESTS") != "1" {
		t.Skip("slow engine test; set EIDOS_FULL_TESTS=1 to run (CI runs the full suite)")
	}
}

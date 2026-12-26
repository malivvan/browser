package browser_test

import (
	"go/build"
	"os"
	"testing"
)

// FullTestsEnv enables the slow end-to-end tests that instantiate the embedded
// wasm engine. Plain `go test ./...` stays fast by skipping them; CI sets
// EIDOS_FULL_TESTS=1 to run the complete suite.
const FullTestsEnv = "EIDOS_FULL_TESTS"

// requireFull skips a slow engine test unless EIDOS_FULL_TESTS=1.
func requireFull(t *testing.T) {
	t.Helper()
	if os.Getenv(FullTestsEnv) != "1" {
		t.Skip("slow engine test; set EIDOS_FULL_TESTS=1 to run (CI runs the full suite)")
	}
}

func buildContext() *build.Context {
	ctx := build.Default
	ctx.CgoEnabled = false
	return &ctx
}

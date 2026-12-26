package browser

import (
	_ "embed"
	"os"
	"path/filepath"

	"github.com/samyfodil/wazy"
)

//go:embed tinybrowser.wasm
var wasm []byte

// compiled holds the engine's compiled code, shared across every runtime of
// the process. A file-backed cache is used when the user cache directory is
// writable so a restart (or a later session after the previous one closed) can
// load the compiled engine instead of recompiling it.
var compiled = newCompilationCache()

func newCompilationCache() wazy.CompilationCache {
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		if cache, err := wazy.NewCompilationCacheWithDir(filepath.Join(dir, "malivvan-browser", "wazy")); err == nil {
			return cache
		}
	}
	return wazy.NewCompilationCache()
}

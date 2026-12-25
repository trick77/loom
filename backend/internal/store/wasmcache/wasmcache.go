// Package wasmcache keeps SQLite's compiled WASM on disk between test
// processes. For tests only, by blank import: every test binary that opens a
// database otherwise compiles the same module again, about 10 s each under
// -race.
package wasmcache

import (
	"os"
	"path/filepath"

	"github.com/ncruces/go-sqlite3"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Without a writable cache dir the tests run the same, only slower: wazero
// fails the compile when it cannot write its entry, so that is tried first.
func init() {
	base, err := os.UserCacheDir()
	if err != nil {
		return
	}
	dir := filepath.Join(base, "loom-test-wasm")
	if cache, err := wazero.NewCompilationCacheWithDir(dir); err == nil && writable(dir) {
		// The driver's own defaults (go-sqlite3 v0.23.3, compileSQLite) plus
		// the cache: setting RuntimeConfig replaces them. wazero keys the
		// entries by its version, the module and the CPU.
		sqlite3.RuntimeConfig = wazero.NewRuntimeConfig().
			WithMemoryLimitPages(4096).
			WithCoreFeatures(api.CoreFeaturesV2).
			WithCompilationCache(cache)
	}
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, "probe-")
	if err != nil {
		return false
	}
	_ = f.Close()
	return os.Remove(f.Name()) == nil
}

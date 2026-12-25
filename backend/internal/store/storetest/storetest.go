// Package storetest opens migrated databases for tests. The migrations run
// once per test binary; every test gets a copy of the result. Running all of
// them for each test was most of the Go suite's time.
package storetest

import (
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/trick77/loom/internal/store"
	_ "github.com/trick77/loom/internal/store/wasmcache"
)

// must is for the setup only: a test database that cannot be made fails every
// test of the binary alike.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

var template = sync.OnceValue(func() []byte {
	dir := must(os.MkdirTemp("", "loom-storetest-"))
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "template.db")
	// The last close checkpoints the WAL: the one file is the whole database.
	must(0, must(store.Open(path)).Close())
	return must(os.ReadFile(path)) //nolint:gosec // the path made above
})

// Open returns a migrated, empty database of the test's own, closed with it.
func Open(t testing.TB) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	must(0, os.WriteFile(path, template(), 0o600))
	db := must(store.Open(path))
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Package storetest opens databases for tests.
package storetest

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/siyamex/XCP/internal/store"
)

// migrated is an empty database at the newest schema. Running every migration
// takes seconds under the race detector, so a test binary does it once.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "xcp-storetest")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "xcp.db")
	db, err := store.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil { // also moves the write-ahead log into the file
		return nil, err
	}
	return os.ReadFile(path)
})

// Open is store.Open for a new database at path, without the wait.
func Open(ctx context.Context, path string) (*store.DB, error) {
	b, err := migrated()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return nil, err
	}
	return store.Open(ctx, path)
}

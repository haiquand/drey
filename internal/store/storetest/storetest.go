// Package storetest provides a fast, isolated SQLite store helper for tests.
//
// The first call runs the full migration sequence once into a temporary
// template.db file, checkpoints and closes it, caches the resulting bytes in
// memory, and deletes the temporary directory. Each subsequent test writes its
// own private copy into t.TempDir() and opens it with store.Open, so tests
// never share database files or connections and never leave template files on
// disk.
package storetest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

var (
	templateMu    sync.Mutex
	templateBytes []byte
)

// TemplateBytes returns an immutable snapshot of a freshly migrated, empty
// SQLite database file. Initialization errors are never cached, so a failed
// attempt will not poison subsequent tests.
func TemplateBytes() ([]byte, error) {
	templateMu.Lock()
	defer templateMu.Unlock()
	if len(templateBytes) > 0 {
		return templateBytes, nil
	}

	dir, err := os.MkdirTemp("", "drey-store-template-*")
	if err != nil {
		return nil, fmt.Errorf("storetest: create temp dir: %w", err)
	}
	defer os.RemoveAll(dir)

	path := filepath.Join(dir, "template.db")
	s, err := store.Open(context.Background(), path)
	if err != nil {
		return nil, fmt.Errorf("storetest: migrate template db: %w", err)
	}
	if err := s.Close(); err != nil {
		return nil, fmt.Errorf("storetest: close template db: %w", err)
	}
	if info, err := os.Stat(path + "-wal"); err == nil && info.Size() > 0 {
		return nil, fmt.Errorf("storetest: template db has uncheckpointed WAL (%d bytes)", info.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("storetest: read template db: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("storetest: template db is empty")
	}
	templateBytes = data
	return templateBytes, nil
}

// Open copies the migrated template database into a fresh t.TempDir() path,
// opens it with store.Open(ctx, path, opts...), and registers t.Cleanup to
// close the store.
func Open(t testing.TB, opts ...store.Option) *store.Store {
	t.Helper()
	return OpenContext(t, context.Background(), opts...)
}

// OpenContext is like Open but passes ctx to store.Open.
func OpenContext(t testing.TB, ctx context.Context, opts ...store.Option) *store.Store {
	t.Helper()
	data, err := TemplateBytes()
	if err != nil {
		t.Fatalf("%v", err)
	}
	path := filepath.Join(t.TempDir(), "drey.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("storetest: write db copy: %v", err)
	}
	s, err := store.Open(ctx, path, opts...)
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("store.Close() error = %v", err)
		}
	})
	return s
}

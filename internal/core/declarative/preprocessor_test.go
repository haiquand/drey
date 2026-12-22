package declarative_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/declarative"
)

func TestScanFilePreprocessorTransformsBeforeParseAndPreservesLocations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.yaml")
	const rawBundle = `version: 1
repositories:
  - name: transformed-repo
    type: local
    location: /srv/transformed
    password: ENCRYPTED_VALUE
`
	if err := os.WriteFile(path, []byte(rawBundle), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	var (
		calls    int
		gotPath  string
		gotRaw   string
		gotCtxOK bool
	)
	transformed := strings.Replace(rawBundle, "ENCRYPTED_VALUE", "in-memory-secret", 1)
	opts := declarative.ValidationOptions{
		FilePreprocessor: func(ctx context.Context, absPath string, raw []byte) ([]byte, error) {
			calls++
			gotPath = absPath
			gotRaw = string(raw)
			gotCtxOK = ctx != nil
			if strings.Contains(string(raw), "in-memory-secret") {
				t.Fatal("preprocessor received transformed bytes instead of raw encrypted bytes")
			}
			return []byte(transformed), nil
		},
	}
	bundle, err := declarative.ScanDirWithOptions(dir, opts)
	if err != nil {
		t.Fatalf("ScanDirWithOptions() error = %v", err)
	}
	if calls != 1 || !gotCtxOK {
		t.Fatalf("preprocessor calls=%d ctxOK=%v, want 1/true", calls, gotCtxOK)
	}
	if gotPath != path {
		t.Fatalf("preprocessor absPath = %q, want %q", gotPath, path)
	}
	if gotRaw != rawBundle {
		t.Fatalf("preprocessor raw bytes = %q, want original encrypted content", gotRaw)
	}
	if len(bundle.Repositories) != 1 || bundle.Repositories[0].Name != "transformed-repo" ||
		bundle.Repositories[0].Password != "in-memory-secret" {
		t.Fatalf("preprocessed bundle = %+v", bundle)
	}
	if bundle.Repositories[0].SourceLocation.File != path || bundle.Repositories[0].SourceLocation.Line != 3 {
		t.Fatalf("source location = %+v, want %s:3", bundle.Repositories[0].SourceLocation, path)
	}

	// A parse error in preprocessed bytes must still point at the original
	// file path and the transformed line number.
	badOpts := declarative.ValidationOptions{
		FilePreprocessor: func(_ context.Context, _ string, _ []byte) ([]byte, error) {
			return []byte("version: 1\nrepositories:\n  - name: bad\n    type: local\n    unknown_field: x\n"), nil
		},
	}
	_, err = declarative.ScanDirWithOptions(dir, badOpts)
	if err == nil {
		t.Fatal("ScanDirWithOptions(bad transformed YAML) unexpectedly succeeded")
	}
	if !errors.Is(err, declarative.ErrInvalidBundle) {
		t.Fatalf("bad transformed YAML error = %v, want ErrInvalidBundle", err)
	}
	if !strings.Contains(err.Error(), path+":5") || !strings.Contains(err.Error(), "unknown_field") {
		t.Fatalf("bad transformed YAML diagnostic = %v, want %s:5 unknown_field", err, path)
	}

	// Errors returned by the preprocessor are surfaced with the file path and
	// the invalid-bundle sentinel.
	sentinel := errors.New("decrypt failed")
	_, err = declarative.ScanDirWithOptions(dir, declarative.ValidationOptions{
		FilePreprocessor: func(_ context.Context, _ string, _ []byte) ([]byte, error) {
			return nil, sentinel
		},
	})
	if err == nil || !errors.Is(err, declarative.ErrInvalidBundle) || !errors.Is(err, sentinel) ||
		!strings.Contains(err.Error(), path) {
		t.Fatalf("preprocessor error = %v, want wrapped sentinel with path", err)
	}
}

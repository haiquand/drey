package declarative

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanRejectsSymlinkEscapingScanRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "bundle")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	secretYAML := "version: 1\nrepositories:\n  - name: escaped\n    type: local\n    location: /tmp/escaped\n"
	if err := os.WriteFile(filepath.Join(outside, "secret.yaml"), []byte(secretYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.yaml"), filepath.Join(root, "escape.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := DiscoverFiles(root, nil); err == nil {
		t.Fatal("DiscoverFiles() accepted a symlink escaping the scan root")
	} else if !errors.Is(err, ErrInvalidBundle) || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("DiscoverFiles() error = %v, want ErrInvalidBundle escape error", err)
	}
	if _, err := ScanDir(root); err == nil {
		t.Fatal("ScanDir() accepted a symlink escaping the scan root")
	}
	if err := LintDir(root); err == nil {
		t.Fatal("LintDir() accepted a symlink escaping the scan root")
	}
}

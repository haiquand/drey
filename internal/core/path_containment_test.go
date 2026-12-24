package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateSourceContainmentRejectsOverlapAndAllowsSiblings(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dataDir := filepath.Join(base, "drey-data")
	repoDir := filepath.Join(base, "repos", "target")
	sourceDir := filepath.Join(base, "source")
	for _, dir := range []string{dataDir, filepath.Join(repoDir, "nested"), sourceDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link-data")
	if err := os.Symlink(dataDir, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	protected := []string{dataDir, repoDir}
	for _, source := range []string{
		dataDir, filepath.Join(dataDir, "data"), link, base,
		repoDir, filepath.Join(repoDir, "nested"), filepath.Join(repoDir, "future-child"),
	} {
		if err := ValidateSourceContainment([]string{source}, protected); err == nil {
			t.Fatalf("ValidateSourceContainment(%q) succeeded, want overlap error", source)
		}
	}
	if err := ValidateSourceContainment([]string{sourceDir}, protected); err != nil {
		t.Fatalf("ValidateSourceContainment(sibling) error = %v", err)
	}
}

func TestValidateSourceContainmentErrorNamesConflict(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	err := ValidateSourceContainment([]string{dir}, []string{filepath.Join(dir, "repo")})
	if err == nil || !strings.Contains(err.Error(), "conflicts with protected Drey state path") {
		t.Fatalf("ValidateSourceContainment() error = %v", err)
	}
}

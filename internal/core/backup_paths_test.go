package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckBackupPathsAllValid(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	status := CheckBackupPaths([]string{dir, file})
	if len(status.Missing) != 0 {
		t.Fatalf("Missing = %v, want none", status.Missing)
	}
	if len(status.Existing) != 2 || status.Existing[0] != dir || status.Existing[1] != file {
		t.Fatalf("Existing = %v, want configured paths", status.Existing)
	}
	if warnings := MissingPathWarnings(status.Missing); len(warnings) != 0 {
		t.Fatalf("MissingPathWarnings() = %v, want none", warnings)
	}
}

func TestCheckBackupPathsPartialMissing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist")
	status := CheckBackupPaths([]string{dir, missing})
	if len(status.Existing) != 1 || status.Existing[0] != dir {
		t.Fatalf("Existing = %v, want [%s]", status.Existing, dir)
	}
	if len(status.Missing) != 1 || status.Missing[0] != missing {
		t.Fatalf("Missing = %v, want [%s]", status.Missing, missing)
	}
	warnings := MissingPathWarnings(status.Missing)
	if len(warnings) != 1 || warnings[0].Source != "path_missing" || warnings[0].Item != missing ||
		!strings.Contains(warnings[0].Message, missing) {
		t.Fatalf("warnings = %+v", warnings)
	}
}

func TestCheckBackupPathsNoneValid(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	missingA := filepath.Join(dir, "a")
	missingB := filepath.Join(dir, "b")
	status := CheckBackupPaths([]string{missingA, missingB})
	if len(status.Existing) != 0 {
		t.Fatalf("Existing = %v, want none", status.Existing)
	}
	if len(status.Missing) != 2 {
		t.Fatalf("Missing = %v, want two", status.Missing)
	}
	err := NoExistingPathsError(status.Missing)
	if err == nil || !strings.Contains(err.Error(), missingA) || !strings.Contains(err.Error(), missingB) {
		t.Fatalf("NoExistingPathsError() = %v, want both missing paths named", err)
	}
}

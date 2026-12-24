package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInspectLocalRepositoryPathStates(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	missing := filepath.Join(root, "missing", "repo")
	info, err := InspectLocalRepositoryPath(missing)
	if err != nil {
		t.Fatalf("InspectLocalRepositoryPath(missing) error = %v", err)
	}
	if info.State != RepositoryPathMissing || info.Exists || info.SuggestedName != "repo" {
		t.Fatalf("missing info = %+v", info)
	}

	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatalf("Mkdir(empty) error = %v", err)
	}
	info, err = InspectLocalRepositoryPath(empty)
	if err != nil || info.State != RepositoryPathEmptyDir || !info.IsDirectory || !info.IsEmpty {
		t.Fatalf("empty info = %+v, %v", info, err)
	}

	restic := filepath.Join(root, "restic")
	if err := os.Mkdir(restic, 0o755); err != nil {
		t.Fatalf("Mkdir(restic) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(restic, "config"), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatalf("WriteFile(config) error = %v", err)
	}
	info, err = InspectLocalRepositoryPath(restic)
	if err != nil || info.State != RepositoryPathResticRepository || !info.IsResticRepository {
		t.Fatalf("restic info = %+v, %v", info, err)
	}

	nonEmpty := filepath.Join(root, "non-empty")
	if err := os.Mkdir(nonEmpty, 0o755); err != nil {
		t.Fatalf("Mkdir(non-empty) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "notes.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatalf("WriteFile(notes) error = %v", err)
	}
	info, err = InspectLocalRepositoryPath(nonEmpty)
	if err != nil || info.State != RepositoryPathNonEmptyDir || info.IsEmpty || info.IsResticRepository {
		t.Fatalf("non-empty info = %+v, %v", info, err)
	}

	file := filepath.Join(root, "plain-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile(file) error = %v", err)
	}
	info, err = InspectLocalRepositoryPath(file)
	if err != nil || info.State != RepositoryPathNotDirectory || info.IsDirectory {
		t.Fatalf("file info = %+v, %v", info, err)
	}
}

func TestInspectLocalRepositoryPathRootSuggestion(t *testing.T) {
	t.Parallel()
	info, err := InspectLocalRepositoryPath(string(filepath.Separator))
	if err != nil {
		t.Fatalf("InspectLocalRepositoryPath(root) error = %v", err)
	}
	if info.SuggestedName != "" {
		t.Fatalf("root suggested name = %q, want empty", info.SuggestedName)
	}
}

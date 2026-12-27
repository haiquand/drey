package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestSourceBoundBackupYAMLRoundTripPreservesExcludes(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("yaml-excl-repo", "/srv/restic/yaml-excl", "pw")
	srcDir := t.TempDir()
	src, err := env.store.CreateSource(t.Context(), store.CreateSourceParams{
		Name:     "yaml-excl-source",
		Paths:    []string{srcDir},
		Excludes: []string{"*.ignored-source"},
	})
	if err != nil {
		t.Fatal(err)
	}
	bak, err := env.store.CreateBackup(t.Context(), store.CreateBackupParams{
		Name:     "yaml-excl-backup",
		RepoID:   repo.ID,
		SourceID: src.ID,
		Sources:  []string{srcDir},
		Excludes: []string{"*.cache", "*.tmp"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Export YAML for the source-bound backup: excludes must be present.
	exported := issue96GetEntityYAML(t, env, "/api/v1/backups/"+bak.ID+"/yaml")
	if !strings.Contains(exported, "*.cache") || !strings.Contains(exported, "*.tmp") {
		t.Fatalf("exported YAML missing backup excludes:\n%s", exported)
	}
	if strings.Contains(exported, "*.ignored-source") {
		t.Fatalf("exported YAML leaked source excludes:\n%s", exported)
	}

	// Re-importing the exported YAML as a new backup preserves excludes.
	reimportedYAML := strings.Replace(exported, "name: yaml-excl-backup", "name: yaml-excl-backup-2", 1)
	created := issue96PostYAML(t, env, "/api/v1/backups/yaml", reimportedYAML)
	rawExcl, ok := created["excludes"].([]any)
	if !ok || len(rawExcl) != 2 || rawExcl[0] != "*.cache" || rawExcl[1] != "*.tmp" {
		t.Fatalf("re-imported backup excludes = %#v, want [*.cache *.tmp]", created["excludes"])
	}

	// Invalid spec.Excludes on a source-bound backup returns backup error text
	// (not "stored source has invalid excludes").
	badYAML := strings.Replace(reimportedYAML, "name: yaml-excl-backup-2", "name: yaml-excl-bad", 1)
	badYAML = strings.Replace(badYAML, "*.cache", "../escape", 1)
	rec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": badYAML})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid excludes status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "stored source has invalid excludes") {
		t.Fatalf("outdated error message returned: %s", rec.Body.String())
	}
}

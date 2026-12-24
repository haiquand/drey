package sync

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestGitOpsSelfBackupBundlesRejectedInPlanAndApply(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		sourceOf func(env *syncEnv, params fullBundleParams) string
	}{
		{
			name: "source equals repository location",
			sourceOf: func(_ *syncEnv, params fullBundleParams) string {
				return params.repoLocation
			},
		},
		{
			name: "source inside data dir",
			sourceOf: func(env *syncEnv, _ fullBundleParams) string {
				return filepath.Join(env.dataDir, "nested-source")
			},
		},
		{
			name: "source contains data dir",
			sourceOf: func(env *syncEnv, _ fullBundleParams) string {
				return filepath.Dir(env.dataDir)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSyncEnv(t)
			params := defaultFullBundle(t)
			params.sourcePath = tc.sourceOf(env, params)
			sha := env.gitRepo.commit(t, map[string]string{"bundle.yaml": renderFullBundle(params)})
			cfg := env.createSync("self-backup", nil)
			engine := env.newEngine()

			if _, err := engine.Plan(env.ctx, cfg.ID); err == nil {
				t.Fatal("Plan() accepted a self-backup bundle")
			} else if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "conflicts with protected Drey state path") {
				t.Fatalf("Plan() error = %v, want ErrValidation containment error", err)
			}
			if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); err == nil {
				t.Fatal("Apply() accepted a self-backup bundle")
			} else if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "conflicts with protected Drey state path") {
				t.Fatalf("Apply() error = %v, want ErrValidation containment error", err)
			}
			if backups, err := env.st.ListBackups(env.ctx); err != nil || len(backups) != 0 {
				t.Fatalf("rejected bundle persisted backups: %+v, %v", backups, err)
			}
			if sources, err := env.st.ListSources(env.ctx); err != nil || len(sources) != 0 {
				t.Fatalf("rejected bundle persisted sources: %+v, %v", sources, err)
			}
			if repos, err := env.st.ListRepositories(env.ctx); err != nil || len(repos) != 0 {
				t.Fatalf("rejected bundle persisted repositories: %+v, %v", repos, err)
			}
			stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
			if err != nil || stored.LastStatus != store.GitSyncStatusFailed {
				t.Fatalf("git sync status after rejected apply = %+v, %v", stored, err)
			}
		})
	}
}

func TestGitOpsBundlePreflightRejectsSourceAtBundleDeclaredRepository(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	repoLocation := filepath.Join(t.TempDir(), "bundle-only-repo")
	bundle := fmt.Sprintf(`version: 1
repositories:
  - name: bundle-only-repo
    type: local
    location: %s
    password: "bundle-only-password"
sources:
  - name: bundle-only-source
    paths:
      - %s
`, quoteYAML(repoLocation), quoteYAML(repoLocation))
	sha := env.gitRepo.commit(t, map[string]string{"bundle/preflight.yaml": bundle})
	cfg := env.createSync("bundle-preflight", nil)
	engine := env.newEngine()

	if _, err := engine.Plan(env.ctx, cfg.ID); err == nil {
		t.Fatal("Plan() accepted a source at a bundle-declared repository location")
	} else if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "conflicts with protected Drey state path") {
		t.Fatalf("Plan() error = %v, want ErrValidation containment error", err)
	}
	if _, err := engine.Apply(env.ctx, ApplyRequest{SyncID: cfg.ID, ExpectedCommitSHA: sha}); err == nil {
		t.Fatal("Apply() accepted a source at a bundle-declared repository location")
	} else if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "conflicts with protected Drey state path") {
		t.Fatalf("Apply() error = %v, want ErrValidation containment error", err)
	}
	if repos, err := env.st.ListRepositories(env.ctx); err != nil || len(repos) != 0 {
		t.Fatalf("rejected bundle persisted repositories: %+v, %v", repos, err)
	}
	if sources, err := env.st.ListSources(env.ctx); err != nil || len(sources) != 0 {
		t.Fatalf("rejected bundle persisted sources: %+v, %v", sources, err)
	}
	if backups, err := env.st.ListBackups(env.ctx); err != nil || len(backups) != 0 {
		t.Fatalf("rejected bundle persisted backups: %+v, %v", backups, err)
	}
	stored, err := env.st.GetGitSyncByID(env.ctx, cfg.ID)
	if err != nil || stored.LastStatus != store.GitSyncStatusFailed {
		t.Fatalf("git sync status after rejected apply = %+v, %v", stored, err)
	}
}

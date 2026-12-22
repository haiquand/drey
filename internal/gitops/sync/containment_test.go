package sync

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestGitOpsSelfBackupBundlesRejectedInPlanAndApply(t *testing.T) {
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

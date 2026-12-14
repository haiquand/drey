package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/store"
)

func TestGetStateEmpty(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	raw := rec.Body.String()
	for _, want := range []string{`"repositories":[]`, `"backups":[]`, `"recent_runs":[]`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("empty state must serialize %s, got %s", want, raw)
		}
	}

	var body stateResponse
	decodeBody(t, rec, &body)
	if body.Version.Component != "drey-server" || body.Version.Version != "test-version" || body.Version.GoVersion == "" {
		t.Fatalf("version = %+v", body.Version)
	}
	if body.Counts != (stateCountsResponse{}) {
		t.Fatalf("counts = %+v, want all zeros", body.Counts)
	}
}

func TestGetStatePopulatedMasksPasswordsAndCounts(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()

	const (
		secretA = "super-secret-repo-pw-alpha"
		secretB = "super-secret-repo-pw-beta"
	)
	repoA := env.createRepositoryViaStore("alpha", "/srv/restic/alpha", secretA)
	repoB := env.createRepositoryViaStore("beta", "/srv/restic/beta", secretB)
	backupA := env.createBackupViaStore("daily-alpha", repoA, "/data/alpha")
	_ = env.createBackupViaStore("daily-beta", repoB, "/data/beta")

	base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	const totalRuns = 22
	var newestID, oldestID string
	for i := range totalRuns {
		run, err := env.store.CreateRun(ctx, store.CreateRunParams{
			RepoID:    repoA.ID,
			BackupID:  &backupA.ID,
			Operation: "backup",
			StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatalf("CreateRun(%d) error = %v", i, err)
		}
		if i == 0 {
			oldestID = run.ID
		}
		if i == totalRuns-1 {
			newestID = run.ID
		}
		switch {
		case i < 2:
			// Leave 2 runs in running state.
		case i < 5:
			if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusInterrupted, ErrorMsg: "crashed"}); err != nil {
				t.Fatalf("FinishRun(interrupted) error = %v", err)
			}
		case i < 9:
			if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusFailed, ErrorMsg: "boom"}); err != nil {
				t.Fatalf("FinishRun(failed) error = %v", err)
			}
		default:
			if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusCompleted}); err != nil {
				t.Fatalf("FinishRun(completed) error = %v", err)
			}
		}
	}

	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	raw := rec.Body.String()
	for _, secret := range []string{secretA, secretB} {
		if strings.Contains(raw, secret) {
			t.Fatalf("state response leaked plaintext repository password %q", secret)
		}
	}

	var body stateResponse
	decodeBody(t, rec, &body)
	if len(body.Repositories) != 2 {
		t.Fatalf("repositories len = %d, want 2", len(body.Repositories))
	}
	for _, repo := range body.Repositories {
		if repo.Password != maskedPassword {
			t.Fatalf("repo %q password = %q, want %q", repo.Name, repo.Password, maskedPassword)
		}
	}
	if len(body.Backups) != 2 {
		t.Fatalf("backups len = %d, want 2", len(body.Backups))
	}
	if len(body.RecentRuns) != stateRecentRunsLimit {
		t.Fatalf("recent_runs len = %d, want %d", len(body.RecentRuns), stateRecentRunsLimit)
	}
	if body.RecentRuns[0].ID != newestID {
		t.Fatalf("recent_runs[0].ID = %q, want newest %q", body.RecentRuns[0].ID, newestID)
	}
	for _, r := range body.RecentRuns {
		if r.ID == oldestID {
			t.Fatalf("oldest run %q should have been truncated past recent limit %d", oldestID, stateRecentRunsLimit)
		}
	}

	wantCounts := stateCountsResponse{
		Repos:       2,
		Backups:     2,
		Runs:        totalRuns,
		Running:     2,
		Interrupted: 3,
		Failed:      4,
	}
	if body.Counts != wantCounts {
		t.Fatalf("counts = %+v, want %+v", body.Counts, wantCounts)
	}
}

func TestGetStateIncludesDefaultRepoDir(t *testing.T) {
	const repoDir = "/var/lib/drey/restic-repos"
	env := newTestEnv(t, func(cfg *Config) { cfg.RepoDir = repoDir })
	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if body.DefaultRepoDir != repoDir {
		t.Fatalf("default_repo_dir = %q, want %q", body.DefaultRepoDir, repoDir)
	}
}

func TestGetStateRequiresAdminToken(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config) { cfg.AdminToken = testAdminToken })

	if rec := env.request(http.MethodGet, "/api/v1/state", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", "wrong-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", testAdminToken); rec.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, want 200", rec.Code)
	}
}

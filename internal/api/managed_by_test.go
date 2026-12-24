package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestUICreateRejectsGitManagedBySpoofing(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("spoof-target", "/srv/restic/spoof-target", "p")
	cases := []struct {
		name    string
		path    string
		payload map[string]any
	}{
		{
			name: "repository",
			path: "/api/v1/repos",
			payload: map[string]any{
				"name": "spoof-repo", "type": "local", "location": "/srv/restic/spoof-repo",
				"origin": "init", "password": "pw", "managed_by": "git:prod",
			},
		},
		{
			name: "source",
			path: "/api/v1/sources",
			payload: map[string]any{
				"name": "spoof-source", "paths": []string{"/data"}, "managed_by": "git:prod",
			},
		},
		{
			name: "backup",
			path: "/api/v1/backups",
			payload: map[string]any{
				"name": "spoof-backup", "repo_id": repo.ID, "sources": []string{"/data"},
				"managed_by": "git:prod",
			},
		},
		{
			name: "hook",
			path: "/api/v1/hooks",
			payload: map[string]any{
				"name": "spoof-hook", "type": "http",
				"config": map[string]any{"url": "https://example.com/hook"}, "managed_by": "git:prod",
			},
		},
		{
			name: "job",
			path: "/api/v1/jobs",
			payload: map[string]any{
				"name": "spoof-job", "mode": "graph",
				"definition": map[string]any{"steps": []any{
					map[string]any{"id": "plan", "action": "plan"},
				}},
				"managed_by": "git:prod",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.request(http.MethodPost, tc.path, tc.payload)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Non-UI owners are rejected on create as well; only "" and "ui" are allowed.
	rec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "spoof-other", "paths": []string{"/data"}, "managed_by": "gitops",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-ui managed_by status = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	ctx := context.Background()
	if _, err := env.store.GetRepositoryByName(ctx, "spoof-repo"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("spoof repository was created: %v", err)
	}
	if _, err := env.store.GetSourceByName(ctx, "spoof-source"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("spoof source was created: %v", err)
	}
	if _, err := env.store.GetBackupByName(ctx, "spoof-backup"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("spoof backup was created: %v", err)
	}
	if _, err := env.store.GetHookByName(ctx, "spoof-hook"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("spoof hook was created: %v", err)
	}
	if _, err := env.store.GetJobByName(ctx, "spoof-job"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("spoof job was created: %v", err)
	}
}

func TestUIUpdateRejectsGitManagedBySpoofing(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("update-spoof-repo", "/srv/restic/update-spoof", "p")
	source, err := env.store.CreateSource(ctx, store.CreateSourceParams{
		Name: "update-spoof-source", Paths: []string{"/data"},
	})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "update-spoof-backup", RepoID: repo.ID, Sources: []string{"/data"},
	})
	if err != nil {
		t.Fatal(err)
	}
	hook, err := env.store.CreateHook(ctx, store.CreateHookParams{
		Name: "update-spoof-hook", Type: store.HookTypeHTTP,
		Config: map[string]any{"url": "https://example.com/hook"}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	proc, err := env.store.CreateJob(ctx, store.CreateJobParams{
		Name: "update-spoof-job", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "plan", "action": "plan"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"repository", http.MethodPatch, "/api/v1/repos/" + repo.ID},
		{"source", http.MethodPut, "/api/v1/sources/" + source.ID},
		{"backup", http.MethodPatch, "/api/v1/backups/" + backup.ID},
		{"hook", http.MethodPut, "/api/v1/hooks/" + hook.ID},
		{"job", http.MethodPut, "/api/v1/jobs/" + proc.ID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.request(tc.method, tc.path, map[string]any{"managed_by": "git:prod"})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
	if got, _ := env.store.GetRepository(ctx, repo.ID); got.ManagedBy != store.DefaultManagedBy {
		t.Fatalf("repository managed_by = %q, want ui", got.ManagedBy)
	}
	if got, _ := env.store.GetSource(ctx, source.ID); got.ManagedBy != store.DefaultManagedBy {
		t.Fatalf("source managed_by = %q, want ui", got.ManagedBy)
	}
	if got, _ := env.store.GetBackup(ctx, backup.ID); got.ManagedBy != store.DefaultManagedBy {
		t.Fatalf("backup managed_by = %q, want ui", got.ManagedBy)
	}
	if got, _ := env.store.GetHook(ctx, hook.ID); got.ManagedBy != store.DefaultManagedBy {
		t.Fatalf("hook managed_by = %q, want ui", got.ManagedBy)
	}
	if got, _ := env.store.GetJob(ctx, proc.ID); got.ManagedBy != store.DefaultManagedBy {
		t.Fatalf("job managed_by = %q, want ui", got.ManagedBy)
	}
}

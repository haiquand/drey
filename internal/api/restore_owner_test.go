package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func intPtr(v int) *int { return &v }

func TestParseRestoreOwnerEnv(t *testing.T) {
	t.Parallel()
	getenv := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	uid, gid, err := ParseRestoreOwnerEnv(nil)
	if err != nil || uid != nil || gid != nil {
		t.Fatalf("nil getenv = (%v, %v, %v), want (nil, nil, nil)", uid, gid, err)
	}
	uid, gid, err = ParseRestoreOwnerEnv(getenv(map[string]string{}))
	if err != nil || uid != nil || gid != nil {
		t.Fatalf("empty env = (%v, %v, %v), want (nil, nil, nil)", uid, gid, err)
	}

	uid, gid, err = ParseRestoreOwnerEnv(getenv(map[string]string{
		EnvRestoreUID: "1000",
		EnvRestoreGID: "2000",
	}))
	if err != nil {
		t.Fatalf("valid env error = %v", err)
	}
	if uid == nil || *uid != 1000 || gid == nil || *gid != 2000 {
		t.Fatalf("valid env = (%v, %v), want (1000, 2000)", uid, gid)
	}

	for name, values := range map[string]map[string]string{
		"only uid":     {EnvRestoreUID: "1000"},
		"only gid":     {EnvRestoreGID: "1000"},
		"zero uid":     {EnvRestoreUID: "0", EnvRestoreGID: "1000"},
		"zero gid":     {EnvRestoreUID: "1000", EnvRestoreGID: "0"},
		"negative uid": {EnvRestoreUID: "-10", EnvRestoreGID: "1000"},
		"negative gid": {EnvRestoreUID: "1000", EnvRestoreGID: "-10"},
		"plus sign":    {EnvRestoreUID: "+1000", EnvRestoreGID: "1000"},
		"alpha secret": {EnvRestoreUID: "sensitive-raw-val", EnvRestoreGID: "1000"},
		"gid secret":   {EnvRestoreUID: "1000", EnvRestoreGID: "sensitive-raw-val"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := ParseRestoreOwnerEnv(getenv(values))
			if err == nil {
				t.Fatalf("ParseRestoreOwnerEnv(%s) error = nil, want error", name)
			}
			if strings.Contains(err.Error(), "sensitive-raw-val") {
				t.Fatalf("error leaked raw env value: %v", err)
			}
		})
	}
}

func TestValidateRestoreOwnerConfig(t *testing.T) {
	t.Parallel()
	if _, _, err := validateRestoreOwnerConfig(intPtr(1000), nil); err == nil {
		t.Fatal("accepted uid without gid")
	}
	if _, _, err := validateRestoreOwnerConfig(nil, intPtr(1000)); err == nil {
		t.Fatal("accepted gid without uid")
	}
	if _, _, err := validateRestoreOwnerConfig(intPtr(0), intPtr(1000)); err == nil {
		t.Fatal("accepted zero uid")
	}
	if _, _, err := validateRestoreOwnerConfig(intPtr(1000), intPtr(-1)); err == nil {
		t.Fatal("accepted negative gid")
	}
}

func TestChownRestoreTargetRecursiveAndSymlinkSafe(t *testing.T) {
	t.Parallel()
	target := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	nestedDir := filepath.Join(target, "sub")
	if err := os.MkdirAll(nestedDir, 0o750); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	nestedFile := filepath.Join(nestedDir, "file.txt")
	if err := os.WriteFile(nestedFile, []byte("restored"), 0o600); err != nil {
		t.Fatalf("write nested file: %v", err)
	}
	linkToFile := filepath.Join(target, "link-file")
	if err := os.Symlink(outsideFile, linkToFile); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	linkToDir := filepath.Join(target, "link-dir")
	if err := os.Symlink(outsideDir, linkToDir); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}

	var called []string
	res := chownRestoreTarget(context.Background(), target, 1000, 1001, func(p string, uid, gid int) error {
		if uid != 1000 || gid != 1001 {
			t.Errorf("unexpected uid/gid %d/%d for %s", uid, gid, p)
		}
		called = append(called, p)
		return nil
	})
	if res.Failed != 0 {
		t.Fatalf("Failed = %d (first=%q), want 0", res.Failed, res.FirstError)
	}
	if res.SkippedSymlinks != 2 {
		t.Fatalf("SkippedSymlinks = %d, want 2", res.SkippedSymlinks)
	}
	if res.Chowned != 3 {
		t.Fatalf("Chowned = %d, want 3 (target, sub, file.txt); called=%v", res.Chowned, called)
	}
	seen := make(map[string]bool, len(called))
	for _, p := range called {
		seen[filepath.Clean(p)] = true
	}
	for _, want := range []string{target, nestedDir, nestedFile} {
		if !seen[filepath.Clean(want)] {
			t.Fatalf("expected %s to be chowned; called=%v", want, called)
		}
	}
	for _, forbidden := range []string{linkToFile, linkToDir, outsideDir, outsideFile} {
		if seen[filepath.Clean(forbidden)] {
			t.Fatalf("forbidden path %s was chowned!", forbidden)
		}
	}
}

func TestChownRestoreTargetRejectsUnsafeTargets(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	regular := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	realTarget := t.TempDir()
	symlinkTarget := filepath.Join(dir, "sym-target")
	if err := os.Symlink(realTarget, symlinkTarget); err != nil {
		t.Fatal(err)
	}

	for name, target := range map[string]string{
		"empty":     "",
		"relative":  "relative/path",
		"traversal": filepath.Join(dir, "..", "other"),
		"root":      "/",
		"missing":   filepath.Join(dir, "does-not-exist"),
		"file":      regular,
		"symlink":   symlinkTarget,
	} {
		t.Run(name, func(t *testing.T) {
			called := 0
			res := chownRestoreTarget(context.Background(), target, 1000, 1000, func(string, int, int) error {
				called++
				return nil
			})
			if res.Failed == 0 {
				t.Fatalf("target %q: Failed = 0, want > 0", target)
			}
			if called != 0 {
				t.Fatalf("target %q: chownFn called %d times, want 0", target, called)
			}
		})
	}
}

func TestChownRestoreTargetPartialFailure(t *testing.T) {
	t.Parallel()
	target := t.TempDir()
	okFile := filepath.Join(target, "ok.txt")
	failFile := filepath.Join(target, "deny.txt")
	if err := os.WriteFile(okFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failFile, []byte("deny"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := chownRestoreTarget(context.Background(), target, 1000, 1000, func(p string, _, _ int) error {
		if filepath.Clean(p) == filepath.Clean(failFile) {
			return os.ErrPermission
		}
		return nil
	})
	if res.Failed != 1 {
		t.Fatalf("Failed = %d, want 1", res.Failed)
	}
	if res.Chowned != 2 {
		t.Fatalf("Chowned = %d, want 2 (target + ok.txt)", res.Chowned)
	}
	if !strings.Contains(res.FirstError, os.ErrPermission.Error()) {
		t.Fatalf("FirstError = %q, want permission denied", res.FirstError)
	}
}

func TestRestoreChownLifecycle(t *testing.T) {
	t.Parallel()
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	t.Run("disabled by default does not chown", func(t *testing.T) {
		env := newTestEnv(t)
		called := 0
		env.server.chownFn = func(string, int, int) error {
			called++
			return nil
		}
		repo := env.createRepositoryViaStore("chown-off", "/srv/restic/co", "pw")
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/restore", map[string]any{
			"snapshot_id": snapshotID,
			"target":      t.TempDir(),
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var accepted runResponse
		decodeBody(t, rec, &accepted)
		run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
		if called != 0 {
			t.Fatalf("chownFn called %d times when disabled, want 0", called)
		}
		if strings.Contains(string(run.Summary), "ownership") {
			t.Fatalf("unexpected ownership field in summary: %s", run.Summary)
		}
	})

	t.Run("enabled chowns recursively on success and skips symlinks", func(t *testing.T) {
		env := newTestEnv(t, func(cfg *Config) {
			cfg.RestoreUID = intPtr(1000)
			cfg.RestoreGID = intPtr(1002)
		})
		target := t.TempDir()
		outside := t.TempDir()
		outsideFile := filepath.Join(outside, "ext.txt")
		if err := os.WriteFile(outsideFile, []byte("ext"), 0o600); err != nil {
			t.Fatal(err)
		}
		restoredFile := filepath.Join(target, "restored.txt")
		if err := os.WriteFile(restoredFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideFile, filepath.Join(target, "ext-link")); err != nil {
			t.Fatal(err)
		}

		var mu sync.Mutex
		var chowned []string
		env.server.chownFn = func(p string, uid, gid int) error {
			mu.Lock()
			defer mu.Unlock()
			if uid != 1000 || gid != 1002 {
				t.Errorf("got uid/gid %d/%d, want 1000/1002", uid, gid)
			}
			chowned = append(chowned, p)
			return nil
		}

		repo := env.createRepositoryViaStore("chown-on", "/srv/restic/con", "pw")
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/restore", map[string]any{
			"snapshot_id": snapshotID,
			"target":      target,
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var accepted runResponse
		decodeBody(t, rec, &accepted)
		run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)

		mu.Lock()
		gotPaths := append([]string(nil), chowned...)
		mu.Unlock()
		if len(gotPaths) != 2 {
			t.Fatalf("chowned = %v, want [target, restored.txt]", gotPaths)
		}
		var summary map[string]any
		if err := json.Unmarshal(run.Summary, &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		ownership, ok := summary["ownership"].(map[string]any)
		if !ok || ownership["chowned"] != float64(2) || ownership["skipped_symlinks"] != float64(1) {
			t.Fatalf("summary ownership = %+v", summary["ownership"])
		}
		logEntry, err := env.store.GetRunLog(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("GetRunLog: %v", err)
		}
		if !strings.Contains(logEntry.Content, "restore ownership updated") {
			t.Fatalf("run log = %q, want ownership summary", logEntry.Content)
		}
	})

	t.Run("restore failure does not chown", func(t *testing.T) {
		env := newTestEnv(t, func(cfg *Config) {
			cfg.RestoreUID = intPtr(1000)
			cfg.RestoreGID = intPtr(1000)
		})
		called := 0
		env.server.chownFn = func(string, int, int) error {
			called++
			return nil
		}
		env.restic.restoreFn = func(_ context.Context, _ core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error) {
			return &core.RestoreResult{CommandResult: core.CommandResult{
				RunID: opts.RunID, Operation: core.OperationRestore, Status: core.StatusFailed, ExitCode: 1,
			}}, errors.New("boom")
		}
		repo := env.createRepositoryViaStore("chown-fail", "/srv/restic/cf", "pw")
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/restore", map[string]any{
			"snapshot_id": snapshotID,
			"target":      t.TempDir(),
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var accepted runResponse
		decodeBody(t, rec, &accepted)
		_ = env.waitForRunStatus(accepted.ID, store.RunStatusFailed, 5*time.Second)
		if called != 0 {
			t.Fatalf("chownFn called %d times on failed restore, want 0", called)
		}
	})

	t.Run("partial chown failure promotes run to completed_with_warnings and logs warning", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		env := newTestEnv(t, func(cfg *Config) {
			cfg.RestoreUID = intPtr(1000)
			cfg.RestoreGID = intPtr(1000)
			cfg.Logger = logger
		})
		target := t.TempDir()
		denyFile := filepath.Join(target, "deny.txt")
		if err := os.WriteFile(denyFile, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		env.server.chownFn = func(p string, _, _ int) error {
			if filepath.Clean(p) == filepath.Clean(denyFile) {
				return os.ErrPermission
			}
			return nil
		}
		repo := env.createRepositoryViaStore("chown-warn", "/srv/restic/cw", "pw")
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/restore", map[string]any{
			"snapshot_id": snapshotID,
			"target":      target,
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var accepted runResponse
		decodeBody(t, rec, &accepted)
		run := env.waitForRunStatus(accepted.ID, store.RunStatusCompletedWithWarnings, 5*time.Second)
		if !strings.Contains(string(run.Summary), "restore ownership update failed") {
			t.Fatalf("summary = %s, want ownership warning", run.Summary)
		}
		logEntry, err := env.store.GetRunLog(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("GetRunLog: %v", err)
		}
		if !strings.Contains(logEntry.Content, "warning: restore ownership update failed") {
			t.Fatalf("run log = %q, want ownership warning", logEntry.Content)
		}
		if !strings.Contains(logBuf.String(), "restore ownership update incomplete") {
			t.Fatalf("server logs = %q, want incomplete warning", logBuf.String())
		}
	})

	t.Run("restore completed_with_warnings still chowns", func(t *testing.T) {
		env := newTestEnv(t, func(cfg *Config) {
			cfg.RestoreUID = intPtr(1000)
			cfg.RestoreGID = intPtr(1000)
		})
		target := t.TempDir()
		var mu sync.Mutex
		called := 0
		env.server.chownFn = func(string, int, int) error {
			mu.Lock()
			called++
			mu.Unlock()
			return nil
		}
		env.restic.restoreFn = func(_ context.Context, _ core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error) {
			return &core.RestoreResult{CommandResult: core.CommandResult{
				RunID: opts.RunID, Operation: core.OperationRestore, Status: core.StatusCompletedWithWarnings, ExitCode: 3,
			}}, nil
		}
		repo := env.createRepositoryViaStore("chown-exit3", "/srv/restic/c3", "pw")
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/restore", map[string]any{
			"snapshot_id": snapshotID,
			"target":      target,
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var accepted runResponse
		decodeBody(t, rec, &accepted)
		run := env.waitForRunStatus(accepted.ID, store.RunStatusCompletedWithWarnings, 5*time.Second)
		if run.ExitCode == nil || *run.ExitCode != 3 {
			t.Fatalf("exit code = %v, want 3", run.ExitCode)
		}
		mu.Lock()
		gotCalled := called
		mu.Unlock()
		if gotCalled != 1 {
			t.Fatalf("chownFn called %d times on exit 3 restore, want 1", gotCalled)
		}
	})

	t.Run("canceled restore does not chown", func(t *testing.T) {
		env := newTestEnv(t, func(cfg *Config) {
			cfg.RestoreUID = intPtr(1000)
			cfg.RestoreGID = intPtr(1000)
		})
		var mu sync.Mutex
		called := 0
		env.server.chownFn = func(string, int, int) error {
			mu.Lock()
			called++
			mu.Unlock()
			return nil
		}
		started := make(chan struct{})
		env.restic.restoreFn = func(ctx context.Context, _ core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error) {
			close(started)
			<-ctx.Done()
			return &core.RestoreResult{CommandResult: core.CommandResult{
				RunID: opts.RunID, Operation: core.OperationRestore, Status: core.StatusCompleted,
			}}, nil
		}
		repo := env.createRepositoryViaStore("chown-cancel", "/srv/restic/cc", "pw")
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/restore", map[string]any{
			"snapshot_id": snapshotID,
			"target":      t.TempDir(),
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var accepted runResponse
		decodeBody(t, rec, &accepted)
		<-started
		if got := env.request(http.MethodPost, "/api/v1/runs/"+accepted.ID+"/cancel", nil).Code; got != http.StatusAccepted {
			t.Fatalf("cancel status = %d, want 202", got)
		}
		_ = env.waitForRunStatus(accepted.ID, store.RunStatusCanceled, 5*time.Second)
		mu.Lock()
		gotCalled := called
		mu.Unlock()
		if gotCalled != 0 {
			t.Fatalf("chownFn called %d times on canceled restore, want 0", gotCalled)
		}
	})
}

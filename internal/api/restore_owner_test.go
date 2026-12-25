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
	"sync/atomic"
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
	res := chownRestoreTarget(context.Background(), target, 1000, 1001, func(root *os.Root, absPath, relName string, uid, gid int) error {
		if root == nil {
			t.Errorf("nil os.Root for %s", absPath)
		}
		if relName != "." && strings.ContainsAny(relName, `/\`) {
			t.Errorf("expected single path component relName, got %q", relName)
		}
		if uid != 1000 || gid != 1001 {
			t.Errorf("unexpected uid/gid %d/%d for %s", uid, gid, absPath)
		}
		called = append(called, absPath)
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

func TestChownRestoreTargetMidWalkDirectorySymlinkSwap(t *testing.T) {
	t.Parallel()
	target := t.TempDir()
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub1 := filepath.Join(target, "sub1")
	sub2 := filepath.Join(target, "sub2")
	for _, dir := range []string{sub1, sub2} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "inside.txt"), []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	swapped := false
	swappedPath := ""
	var called []string
	res := chownRestoreTarget(context.Background(), target, 1000, 1001, func(_ *os.Root, absPath, _ string, _, _ int) error {
		called = append(called, absPath)
		// Wait until ReadDir(".") has already snapshotted both sub1 and sub2,
		// then replace the unvisited sibling directory with a symlink to outside.
		if !swapped && (filepath.Clean(absPath) == filepath.Clean(sub1) || filepath.Clean(absPath) == filepath.Clean(sub2)) {
			other := sub2
			if filepath.Clean(absPath) == filepath.Clean(sub2) {
				other = sub1
			}
			if err := os.RemoveAll(other); err != nil {
				return err
			}
			if err := os.Symlink(outside, other); err != nil {
				return err
			}
			swapped = true
			swappedPath = other
		}
		return nil
	})
	if !swapped {
		t.Fatal("test setup error: sibling swap did not trigger")
	}
	if res.Failed != 0 {
		t.Fatalf("Failed = %d (first=%q), want 0", res.Failed, res.FirstError)
	}
	if res.SkippedSymlinks != 1 {
		t.Fatalf("SkippedSymlinks = %d, want 1", res.SkippedSymlinks)
	}
	for _, p := range called {
		clean := filepath.Clean(p)
		if clean == filepath.Clean(victim) || clean == filepath.Clean(outside) ||
			clean == filepath.Clean(filepath.Join(swappedPath, "victim.txt")) ||
			clean == filepath.Clean(filepath.Join(swappedPath, "inside.txt")) {
			t.Fatalf("escaped restore target and attempted to chown %s (all=%v)", p, called)
		}
	}
}

func TestChownRestoreTargetConcurrentSymlinkSwap(t *testing.T) {
	t.Parallel()
	target := t.TempDir()
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapPath := filepath.Join(target, "swap")
	if err := os.MkdirAll(swapPath, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(swapPath, "safe.txt"), []byte("safe"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		useLink := true
		for !stop.Load() {
			tmp := filepath.Join(target, "swap-tmp")
			_ = os.RemoveAll(tmp)
			if useLink {
				_ = os.Symlink(outside, tmp)
			} else {
				if err := os.MkdirAll(tmp, 0o750); err == nil {
					_ = os.WriteFile(filepath.Join(tmp, "safe.txt"), []byte("safe"), 0o600)
				}
			}
			_ = os.RemoveAll(swapPath)
			_ = os.Rename(tmp, swapPath)
			useLink = !useLink
		}
	}()

	var escaped atomic.Bool
	for range 50 {
		_ = chownRestoreTarget(context.Background(), target, 1000, 1001, func(root *os.Root, absPath, relName string, _, _ int) error {
			if strings.HasSuffix(filepath.Clean(absPath), "victim.txt") {
				escaped.Store(true)
			}
			// Verify the opened root itself never refers to outside.
			if info, err := root.Stat("."); err == nil {
				if outInfo, oerr := os.Stat(outside); oerr == nil && os.SameFile(info, outInfo) {
					escaped.Store(true)
				}
			}
			if relName != "." && strings.ContainsAny(relName, `/\`) {
				escaped.Store(true)
			}
			return nil
		})
	}
	stop.Store(true)
	wg.Wait()
	if escaped.Load() {
		t.Fatal("concurrent directory-to-symlink swap escaped restore target")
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
		"traversal": dir + "/../other",
		"root":      "/",
		"missing":   filepath.Join(dir, "does-not-exist"),
		"file":      regular,
		"symlink":   symlinkTarget,
	} {
		t.Run(name, func(t *testing.T) {
			called := 0
			res := chownRestoreTarget(context.Background(), target, 1000, 1000, func(*os.Root, string, string, int, int) error {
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

	res := chownRestoreTarget(context.Background(), target, 1000, 1000, func(_ *os.Root, absPath, _ string, _, _ int) error {
		if filepath.Clean(absPath) == filepath.Clean(failFile) {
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

func TestApplyRestoreOwnershipSanitizesLogs(t *testing.T) {
	t.Parallel()
	const secret = "super-secret-repo-pw"
	var buf bytes.Buffer
	env := newTestEnv(t, func(cfg *Config) {
		cfg.RestoreUID = intPtr(1000)
		cfg.RestoreGID = intPtr(1000)
		cfg.Logger = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	})
	target := filepath.Join(t.TempDir(), "dir-"+secret)
	if err := os.MkdirAll(target, 0o750); err != nil {
		t.Fatal(err)
	}
	env.server.chownFn = func(*os.Root, string, string, int, int) error {
		return errors.New("denied accessing " + secret)
	}
	res := env.server.applyRestoreOwnership(context.Background(), "run-1", target, []byte(secret))
	if res.Failed == 0 {
		t.Fatal("expected failure")
	}
	if strings.Contains(buf.String(), secret) {
		t.Fatalf("server warning log leaked secret: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "***") {
		t.Fatalf("server warning log missing redaction mask: %s", buf.String())
	}
}

func waitForLogSubstring(t *testing.T, buf *syncBuffer, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := buf.String()
		if strings.Contains(got, want) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q in logs: %q", want, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestApplyRestoreChownToFinishParamsSkipsCanceled(t *testing.T) {
	t.Parallel()
	params := store.FinishRunParams{
		Status:   store.RunStatusCanceled,
		ErrorMsg: "run canceled",
	}
	applyRestoreChownToFinishParams(&params, &restoreChownResult{
		UID: 1000, GID: 1000, Failed: 1, FirstError: "permission denied",
	})
	if params.Status != store.RunStatusCanceled {
		t.Fatalf("status = %q, want canceled", params.Status)
	}
	if len(params.Summary) != 0 {
		t.Fatalf("canceled summary was modified: %s", params.Summary)
	}
}

func TestRestoreChownLifecycle(t *testing.T) {
	t.Parallel()
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	t.Run("disabled by default does not chown", func(t *testing.T) {
		env := newTestEnv(t)
		var called atomic.Int64
		env.server.chownFn = func(*os.Root, string, string, int, int) error {
			called.Add(1)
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
		if got := called.Load(); got != 0 {
			t.Fatalf("chownFn called %d times when disabled, want 0", got)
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
		env.server.chownFn = func(_ *os.Root, absPath, _ string, uid, gid int) error {
			mu.Lock()
			defer mu.Unlock()
			if uid != 1000 || gid != 1002 {
				t.Errorf("got uid/gid %d/%d, want 1000/1002", uid, gid)
			}
			chowned = append(chowned, absPath)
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
		var called atomic.Int64
		env.server.chownFn = func(*os.Root, string, string, int, int) error {
			called.Add(1)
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
		if got := called.Load(); got != 0 {
			t.Fatalf("chownFn called %d times on failed restore, want 0", got)
		}
	})

	t.Run("partial chown failure promotes run to completed_with_warnings and logs warning", func(t *testing.T) {
		var logBuf syncBuffer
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
		env.server.chownFn = func(_ *os.Root, absPath, _ string, _, _ int) error {
			if filepath.Clean(absPath) == filepath.Clean(denyFile) {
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
		logs := waitForLogSubstring(t, &logBuf, "restore finished", 5*time.Second)
		if !strings.Contains(logs, "restore ownership update incomplete") {
			t.Fatalf("server logs = %q, want incomplete warning", logs)
		}
	})

	t.Run("restore completed_with_warnings still chowns", func(t *testing.T) {
		env := newTestEnv(t, func(cfg *Config) {
			cfg.RestoreUID = intPtr(1000)
			cfg.RestoreGID = intPtr(1000)
		})
		target := t.TempDir()
		var called atomic.Int64
		env.server.chownFn = func(*os.Root, string, string, int, int) error {
			called.Add(1)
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
		if got := called.Load(); got != 1 {
			t.Fatalf("chownFn called %d times on exit 3 restore, want 1", got)
		}
	})

	t.Run("canceled restore does not chown", func(t *testing.T) {
		env := newTestEnv(t, func(cfg *Config) {
			cfg.RestoreUID = intPtr(1000)
			cfg.RestoreGID = intPtr(1000)
		})
		var called atomic.Int64
		env.server.chownFn = func(*os.Root, string, string, int, int) error {
			called.Add(1)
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
		if got := called.Load(); got != 0 {
			t.Fatalf("chownFn called %d times on canceled restore, want 0", got)
		}
	})
}

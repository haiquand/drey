package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

type testRepo struct {
	bare string
	work string
}

func newTestRepo(t *testing.T) *testRepo {
	t.Helper()
	t.Setenv(EnvAllowLocalRepos, "true")
	root := t.TempDir()
	bare := filepath.Join(root, "repo.git")
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(bare, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, bare, "init", "--bare", "-b", "main")
	runGit(t, work, "init", "-b", "main")
	runGit(t, work, "config", "user.email", "test@example.com")
	runGit(t, work, "config", "user.name", "Test")
	runGit(t, work, "config", "commit.gpgsign", "false")
	runGit(t, work, "remote", "add", "origin", bare)
	return &testRepo{bare: bare, work: work}
}

func (r *testRepo) commit(t *testing.T, files map[string]string, remove ...string) string {
	t.Helper()
	for path, content := range files {
		full := filepath.Join(r.work, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range remove {
		if err := os.Remove(filepath.Join(r.work, filepath.FromSlash(path))); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	runGit(t, r.work, "add", "-A")
	runGit(t, r.work, "commit", "--allow-empty", "-m", "test commit")
	runGit(t, r.work, "push", "origin", "main")
	return runGit(t, r.work, "rev-parse", "HEAD")
}

func TestPullerCloneUpdateAndCleanDeletedFiles(t *testing.T) {
	repo := newTestRepo(t)
	firstSHA := repo.commit(t, map[string]string{
		"bundle.yaml":      "version: 1\n",
		"nested/old.yaml":  "version: 1\n",
		"nested/keep.yaml": "version: 1\n",
	})
	dataDir := t.TempDir()
	puller := NewPuller(dataDir)
	ctx := context.Background()

	result, err := puller.Sync(ctx, PullRequest{SyncID: "sync-one", RepoURL: repo.bare, Branch: "main"})
	if err != nil {
		t.Fatalf("Sync(first) error = %v", err)
	}
	wantWorkDir := filepath.Join(dataDir, "gitops", "sync-one")
	if result.WorkDir != wantWorkDir || result.CommitSHA != firstSHA {
		t.Fatalf("first result = %+v, want workdir %q sha %q", result, wantWorkDir, firstSHA)
	}
	for _, rel := range []string{"bundle.yaml", "nested/old.yaml", "nested/keep.yaml"} {
		if _, err := os.Stat(filepath.Join(result.WorkDir, rel)); err != nil {
			t.Fatalf("missing cloned file %s: %v", rel, err)
		}
	}

	secondSHA := repo.commit(t, map[string]string{
		"bundle.yaml": "version: 1\n# updated\n",
		"new.yaml":    "version: 1\n",
	}, "nested/old.yaml")
	result, err = puller.Sync(ctx, PullRequest{SyncID: "sync-one", RepoURL: repo.bare, Branch: "main"})
	if err != nil {
		t.Fatalf("Sync(second) error = %v", err)
	}
	if result.CommitSHA != secondSHA {
		t.Fatalf("second commit = %q, want %q", result.CommitSHA, secondSHA)
	}
	if _, err := os.Stat(filepath.Join(result.WorkDir, "nested/old.yaml")); !os.IsNotExist(err) {
		t.Fatalf("deleted file still present after reset/clean: %v", err)
	}
	if _, err := os.Stat(filepath.Join(result.WorkDir, "new.yaml")); err != nil {
		t.Fatalf("new file missing after update: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(result.WorkDir, "bundle.yaml"))
	if err != nil || !strings.Contains(string(content), "updated") {
		t.Fatalf("bundle.yaml content = %q, err = %v", content, err)
	}
}

func TestPullerChangedRemoteURLReclones(t *testing.T) {
	first := newTestRepo(t)
	first.commit(t, map[string]string{"first.yaml": "version: 1\n"})
	second := newTestRepo(t)
	secondSHA := second.commit(t, map[string]string{"second.yaml": "version: 1\n"})

	puller := NewPuller(t.TempDir())
	ctx := context.Background()
	if _, err := puller.Sync(ctx, PullRequest{SyncID: "sync-remote", RepoURL: first.bare, Branch: "main"}); err != nil {
		t.Fatalf("Sync(first remote) error = %v", err)
	}
	result, err := puller.Sync(ctx, PullRequest{SyncID: "sync-remote", RepoURL: second.bare, Branch: "main"})
	if err != nil {
		t.Fatalf("Sync(second remote) error = %v", err)
	}
	if result.CommitSHA != secondSHA {
		t.Fatalf("commit = %q, want %q", result.CommitSHA, secondSHA)
	}
	if _, err := os.Stat(filepath.Join(result.WorkDir, "second.yaml")); err != nil {
		t.Fatalf("second remote file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(result.WorkDir, "first.yaml")); !os.IsNotExist(err) {
		t.Fatalf("stale file from first remote remains: %v", err)
	}
}

func TestPullerRejectsFlagInjectionAndUnsafeIDs(t *testing.T) {
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	puller := NewPuller(t.TempDir())
	ctx := context.Background()

	cases := []struct {
		name string
		req  PullRequest
	}{
		{"url flag", PullRequest{SyncID: "ok", RepoURL: "--upload-pack=evil", Branch: "main"}},
		{"branch flag", PullRequest{SyncID: "ok", RepoURL: repo.bare, Branch: "--upload-pack=evil"}},
		{"sync id traversal", PullRequest{SyncID: "../escape", RepoURL: repo.bare, Branch: "main"}},
		{"sync id separator", PullRequest{SyncID: "a/b", RepoURL: repo.bare, Branch: "main"}},
		{"sync id backslash", PullRequest{SyncID: `a\b`, RepoURL: repo.bare, Branch: "main"}},
		{"empty branch", PullRequest{SyncID: "ok", RepoURL: repo.bare, Branch: " "}},
		{"empty url", PullRequest{SyncID: "ok", RepoURL: "", Branch: "main"}},
		{"embedded credentials", PullRequest{SyncID: "ok", RepoURL: "https://user:secretpass@example.com/repo.git", Branch: "main"}},
		{"ext remote helper", PullRequest{SyncID: "ok", RepoURL: "ext::sh -c id", Branch: "main"}},
		{"ftp scheme", PullRequest{SyncID: "ok", RepoURL: "ftp://example.com/repo.git", Branch: "main"}},
		{"http scheme", PullRequest{SyncID: "ok", RepoURL: "http://example.com/repo.git", Branch: "main"}},
		{"scp style", PullRequest{SyncID: "ok", RepoURL: "git@example.com:org/repo.git", Branch: "main"}},
		{"branch traversal", PullRequest{SyncID: "ok", RepoURL: repo.bare, Branch: "main..evil"}},
		{"branch whitespace", PullRequest{SyncID: "ok", RepoURL: repo.bare, Branch: "main branch"}},
		{"branch refspec", PullRequest{SyncID: "ok", RepoURL: repo.bare, Branch: "main:evil"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := puller.Sync(ctx, tc.req); err == nil {
				t.Fatalf("Sync(%+v) succeeded, want error", tc.req)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(puller.DataDir, "escape")); !os.IsNotExist(err) {
		t.Fatalf("sync id traversal created an escaped directory: %v", err)
	}
	if _, err := puller.WorkspacePath("../escape"); err == nil {
		t.Fatal("WorkspacePath accepted traversal id")
	}
}

func TestPullerConcurrentSameSyncSerializes(t *testing.T) {
	repo := newTestRepo(t)
	sha := repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	puller := NewPuller(t.TempDir())
	ctx := context.Background()

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	results := make(chan PullResult, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := puller.Sync(ctx, PullRequest{SyncID: "shared", RepoURL: repo.bare, Branch: "main"})
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}()
	}
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		t.Fatalf("concurrent Sync error = %v", err)
	}
	count := 0
	for result := range results {
		count++
		if result.CommitSHA != sha {
			t.Fatalf("concurrent result commit = %q, want %q", result.CommitSHA, sha)
		}
	}
	if count != workers {
		t.Fatalf("successful concurrent pulls = %d, want %d", count, workers)
	}
}

func TestPullerPATTransientHeaderNotPersisted(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up git: %v", err)
	}
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	script := filepath.Join(dir, "git-wrapper.sh")
	scriptContent := "#!/bin/sh\n" +
		"{\n" +
		"  printf 'COUNT=%s\\n' \"$GIT_CONFIG_COUNT\"\n" +
		"  printf 'KEY=%s\\n' \"$GIT_CONFIG_KEY_0\"\n" +
		"  printf 'VALUE=%s\\n' \"$GIT_CONFIG_VALUE_0\"\n" +
		"  printf 'PROMPT=%s\\n' \"$GIT_TERMINAL_PROMPT\"\n" +
		"  for a in \"$@\"; do printf 'ARG=%s\\n' \"$a\"; done\n" +
		"} >> \"$DREY_GIT_LOG\"\n" +
		"exec " + realGit + " \"$@\"\n"
	if err := os.WriteFile(script, []byte(scriptContent), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DREY_GIT_LOG", logPath)

	const pat = "ghp_super_secret_pat_123456"
	puller := &Puller{DataDir: filepath.Join(dir, "data"), GitBin: script}
	result, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "pat-sync",
		RepoURL: repo.bare,
		Branch:  "main",
		PAT:     pat,
	})
	if err != nil {
		t.Fatalf("Sync(PAT) error = %v", err)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read git log: %v", err)
	}
	logText := string(logged)
	for _, want := range []string{
		"COUNT=1",
		"KEY=http.extraHeader",
		"VALUE=Authorization: Bearer " + pat,
		"PROMPT=0",
		"ARG=-c",
		"ARG=protocol.ext.allow=never",
		"ARG=core.symlinks=false",
		"ARG=core.hooksPath=/dev/null",
		"ARG=--",
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("git wrapper log missing %q:\n%s", want, logText)
		}
	}
	for _, line := range strings.Split(logText, "\n") {
		if strings.HasPrefix(line, "ARG=") && strings.Contains(line, pat) {
			t.Fatalf("git wrapper logged PAT in argv: %q", line)
		}
	}
	configBytes, err := os.ReadFile(filepath.Join(result.WorkDir, ".git", "config"))
	if err != nil {
		t.Fatalf("read .git/config: %v", err)
	}
	configText := string(configBytes)
	if strings.Contains(configText, pat) || strings.Contains(strings.ToLower(configText), "extraheader") || strings.Contains(configText, "Authorization") {
		t.Fatalf(".git/config persisted credentials:\n%s", configText)
	}
}

func TestPullerPATScrubbedFromErrors(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "git-fail.sh")
	scriptContent := "#!/bin/sh\n" +
		"printf 'fatal: Authorization: Bearer %s\\n' \"$GIT_CONFIG_VALUE_0\" >&2\n" +
		"exit 1\n"
	if err := os.WriteFile(script, []byte(scriptContent), 0o755); err != nil {
		t.Fatal(err)
	}
	const pat = "ghp_error_secret_987654"
	puller := &Puller{DataDir: filepath.Join(dir, "data"), GitBin: script}
	_, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "pat-error",
		RepoURL: "https://example.com/repo.git",
		Branch:  "main",
		PAT:     pat,
	})
	if err == nil {
		t.Fatal("Sync with failing git succeeded, want error")
	}
	if !errors.Is(err, ErrCommandFailed) {
		t.Fatalf("error = %v, want ErrCommandFailed", err)
	}
	message := err.Error()
	if strings.Contains(message, pat) {
		t.Fatalf("error leaked PAT: %s", message)
	}
	if !strings.Contains(message, "***") {
		t.Fatalf("error was not sanitized: %s", message)
	}
}

func TestPullerCleanupRemovesOnlyTargetWorkspace(t *testing.T) {
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	puller := NewPuller(t.TempDir())
	ctx := context.Background()
	first, err := puller.Sync(ctx, PullRequest{SyncID: "first", RepoURL: repo.bare, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := puller.Sync(ctx, PullRequest{SyncID: "second", RepoURL: repo.bare, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := puller.Cleanup("first"); err != nil {
		t.Fatalf("Cleanup(first) error = %v", err)
	}
	if _, err := os.Stat(first.WorkDir); !os.IsNotExist(err) {
		t.Fatalf("first workspace still exists: %v", err)
	}
	if _, err := os.Stat(second.WorkDir); err != nil {
		t.Fatalf("second workspace was removed: %v", err)
	}
	if err := puller.Cleanup("../escape"); err == nil {
		t.Fatal("Cleanup accepted traversal id")
	}
}

func TestValidateRepoURLAllowsApprovedSchemesAndRejectsRemoteHelpers(t *testing.T) {
	t.Setenv(EnvAllowLocalRepos, "true")
	for _, raw := range []string{
		"https://[::1]/repo.git",
		"https://example.com/repo.git",
		"ssh://git@example.com/repo.git",
		"ssh://example.com/repo.git",
		"git://example.com/repo.git",
		"file:///tmp/repo.git",
		"/tmp/local-repo.git",
		"relative/local-repo.git",
	} {
		if got, err := validateRepoURL(raw); err != nil || got != raw {
			t.Fatalf("validateRepoURL(%q) = %q, %v; want accepted", raw, got, err)
		}
	}
	for _, raw := range []string{
		"ext::sh -c id",
		"fd::3",
		"git@example.com:org/repo.git",
		"ftp://example.com/repo.git",
		"http://example.com/repo.git",
		"https://user:pass@example.com/repo.git",
		"ssh://user:pass@example.com/repo.git",
		"--upload-pack=evil",
		"-oProxyCommand=evil",
		"ssh://-oProxyCommand=evil/repo",
		"ssh://-oProxyCommand=evil@example.com/repo",
		"ssh://%2DoProxyCommand=evil@example.com/repo",
		"ssh://git@-evil/repo",
		"https://-evil/repo.git",
		"git://-evil/repo.git",
		"https://%2Devil/repo.git",
	} {
		if _, err := validateRepoURL(raw); err == nil {
			t.Fatalf("validateRepoURL(%q) accepted unsafe URL", raw)
		}
	}
}

func TestLocalRepoPathsRequireExactEnvOptIn(t *testing.T) {
	for _, value := range []string{"", "false", "1", "TRUE", "yes", " true "} {
		t.Setenv(EnvAllowLocalRepos, value)
		for _, raw := range []string{"/tmp/local-repo.git", "file:///tmp/repo.git", "relative/repo"} {
			if _, err := validateRepoURL(raw); err == nil || !errors.Is(err, ErrUnsafeRepoURL) {
				t.Fatalf("validateRepoURL(%q) with env %q error = %v, want ErrUnsafeRepoURL", raw, value, err)
			}
		}
	}
	t.Setenv(EnvAllowLocalRepos, "true")
	if _, err := validateRepoURL("/tmp/local-repo.git"); err != nil {
		t.Fatalf("validateRepoURL(local) with exact true error = %v", err)
	}
}

func TestValidateBranchRejectsUnsafeNames(t *testing.T) {
	for _, valid := range []string{"main", "release/1.2", "feature/foo_bar-1", "v1.0.0"} {
		if got, err := validateBranch(valid); err != nil || got != valid {
			t.Fatalf("validateBranch(%q) = %q, %v; want accepted", valid, got, err)
		}
	}
	for _, invalid := range []string{
		"", " ", "main ", " main", "-main", "main..evil", "main branch", "main\tref",
		"main:ref", "main~1", "main^", "main?", "main*", "main[", "main\\ref",
		"main@evil", "main@{1}", "@", "refs//main", "/main", "main/", "main.",
		".hidden", "main.lock", "release/.hidden", "+main",
	} {
		if _, err := validateBranch(invalid); err == nil || !errors.Is(err, ErrUnsafeBranch) {
			t.Fatalf("validateBranch(%q) error = %v, want ErrUnsafeBranch", invalid, err)
		}
	}
}

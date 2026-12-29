package git

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
)

func requireHostGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("host git CLI not available (required for GitOps test fixtures / git-http-backend): %v", err)
	}
}

func requireGitHTTPBackend(t *testing.T) string {
	t.Helper()
	requireHostGit(t)
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skipf("host git --exec-path failed (required for git-http-backend fixture): %v", err)
	}
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skipf("host git-http-backend not available at %s: %v", backend, err)
	}
	return backend
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	requireHostGit(t)
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

type testRepo struct {
	root string
	bare string
	work string
}

func newTestRepo(t *testing.T) *testRepo {
	t.Helper()
	requireHostGit(t)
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
	runGit(t, bare, "config", "http.uploadpack", "true")
	runGit(t, work, "init", "-b", "main")
	runGit(t, work, "config", "user.email", "test@example.com")
	runGit(t, work, "config", "user.name", "Test")
	runGit(t, work, "config", "commit.gpgsign", "false")
	runGit(t, work, "remote", "add", "origin", bare)
	return &testRepo{root: root, bare: bare, work: work}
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

func (r *testRepo) forcePushOrphan(t *testing.T, files map[string]string) string {
	t.Helper()
	orphan := filepath.Join(r.root, "orphan-"+filepath.Base(t.TempDir()))
	if err := os.MkdirAll(orphan, 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(t, orphan, "init", "-b", "main")
	runGit(t, orphan, "config", "user.email", "test@example.com")
	runGit(t, orphan, "config", "user.name", "Test")
	runGit(t, orphan, "config", "commit.gpgsign", "false")
	runGit(t, orphan, "remote", "add", "origin", r.bare)
	for path, content := range files {
		full := filepath.Join(orphan, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, orphan, "add", "-A")
	runGit(t, orphan, "commit", "-m", "orphan force-push")
	runGit(t, orphan, "push", "--force", "origin", "main")
	return runGit(t, orphan, "rev-parse", "HEAD")
}

func (r *testRepo) commitSymlink(t *testing.T, linkPath, target string) string {
	t.Helper()
	full := filepath.Join(r.work, filepath.FromSlash(linkPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, full); err != nil {
		t.Fatal(err)
	}
	runGit(t, r.work, "add", "-A")
	runGit(t, r.work, "commit", "-m", "add symlink")
	runGit(t, r.work, "push", "origin", "main")
	return runGit(t, r.work, "rev-parse", "HEAD")
}

func startHTTPSGitServer(t *testing.T, repo *testRepo, expectedPAT string, authSeen *atomic.Bool, sawAuthHeader *atomic.Value) *httptest.Server {
	t.Helper()
	backend := requireGitHTTPBackend(t)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth := r.Header.Get("Authorization")
		if sawAuthHeader != nil && gotAuth != "" {
			sawAuthHeader.Store(gotAuth)
		}
		if expectedPAT != "" {
			user, pass, ok := r.BasicAuth()
			if !ok || user != httpBasicAuthUsername || pass != expectedPAT {
				w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
				http.Error(w, "unauthorized: Authorization: Bearer "+expectedPAT, http.StatusUnauthorized)
				return
			}
			if authSeen != nil {
				authSeen.Store(true)
			}
		}
		cgiHandler := &cgi.Handler{
			Path: backend,
			Dir:  repo.root,
			Env: []string{
				"GIT_PROJECT_ROOT=" + repo.root,
				"GIT_HTTP_EXPORT_ALL=1",
			},
		}
		cgiHandler.ServeHTTP(w, r)
	})
	ts := httptest.NewTLSServer(handler)
	t.Cleanup(ts.Close)

	// Install the test HTTPS server's TLS-trusting client in go-git's transport
	// registry for the duration of the test (restored in Cleanup).
	client.InstallProtocol("https", githttp.NewClient(ts.Client()))
	t.Cleanup(func() {
		client.InstallProtocol("https", githttp.DefaultClient)
	})
	return ts
}

func assertShallowSingleCommit(t *testing.T, workDir, wantBranch string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(workDir, ".git", "shallow")); err != nil {
		t.Fatalf("expected shallow clone (.git/shallow missing): %v", err)
	}
	if count := runGit(t, workDir, "rev-list", "--count", "HEAD"); count != "1" {
		t.Fatalf("shallow commit count = %s, want 1", count)
	}
	if branch := runGit(t, workDir, "rev-parse", "--abbrev-ref", "HEAD"); branch != wantBranch {
		t.Fatalf("HEAD branch = %q, want %q", branch, wantBranch)
	}
}

func TestPullerCloneUpdateAndCleanDeletedFiles(t *testing.T) {
	repo := newTestRepo(t)
	firstSHA := repo.commit(t, map[string]string{
		"bundle.yaml":      "version: 1\n",
		"nested/old.yaml":  "version: 1\n",
		"nested/keep.yaml": "version: 1\n",
	})
	dataDir := t.TempDir()
	puller := NewPuller(dataDir, WithAllowLocalRepos(true))
	ctx := context.Background()

	result, err := puller.Sync(ctx, PullRequest{SyncID: "sync-one", RepoURL: repo.bare, Branch: "main"})
	if err != nil {
		t.Fatalf("Sync(first) error = %v", err)
	}
	wantWorkDir := filepath.Join(dataDir, "gitops", "sync-one")
	if result.WorkDir != wantWorkDir || result.CommitSHA != firstSHA {
		t.Fatalf("first result = %+v, want workdir %q sha %q", result, wantWorkDir, firstSHA)
	}
	assertShallowSingleCommit(t, result.WorkDir, "main")
	for _, rel := range []string{"bundle.yaml", "nested/old.yaml", "nested/keep.yaml"} {
		if _, err := os.Stat(filepath.Join(result.WorkDir, rel)); err != nil {
			t.Fatalf("missing cloned file %s: %v", rel, err)
		}
	}

	// Dirty the worktree (untracked file, untracked dir, modified tracked file)
	// and verify even an up-to-date Sync cleans everything.
	if err := os.WriteFile(filepath.Join(result.WorkDir, "untracked.txt"), []byte("dirty"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(result.WorkDir, "untracked-dir"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(result.WorkDir, "untracked-dir", "junk.txt"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(result.WorkDir, "bundle.yaml"), []byte("dirty local edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err = puller.Sync(ctx, PullRequest{SyncID: "sync-one", RepoURL: repo.bare, Branch: "main"})
	if err != nil {
		t.Fatalf("Sync(up-to-date clean) error = %v", err)
	}
	if result.CommitSHA != firstSHA {
		t.Fatalf("up-to-date commit = %q, want %q", result.CommitSHA, firstSHA)
	}
	for _, dirty := range []string{"untracked.txt", "untracked-dir"} {
		if _, err := os.Stat(filepath.Join(result.WorkDir, dirty)); !os.IsNotExist(err) {
			t.Fatalf("dirty path %s survived Sync: %v", dirty, err)
		}
	}
	restored, err := os.ReadFile(filepath.Join(result.WorkDir, "bundle.yaml"))
	if err != nil || string(restored) != "version: 1\n" {
		t.Fatalf("bundle.yaml not restored after clean = %q, err = %v", restored, err)
	}

	// Incremental update: add, modify, delete.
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
	assertShallowSingleCommit(t, result.WorkDir, "main")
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

func TestPullerForcePushAndRewrittenHistory(t *testing.T) {
	for _, tc := range []struct {
		name  string
		https bool
	}{
		{name: "local"},
		{name: "https", https: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTestRepo(t)
			repo.commit(t, map[string]string{
				"old-a.yaml":  "v: 1\n",
				"shared.yaml": "v: 1\n",
			})
			repo.commit(t, map[string]string{
				"old-b.yaml": "v: 2\n",
			})

			repoURL := repo.bare
			pat := ""
			if tc.https {
				pat = "ghp_force_push_secret_123456"
				ts := startHTTPSGitServer(t, repo, pat, nil, nil)
				repoURL = ts.URL + "/repo.git"
			}

			puller := NewPuller(t.TempDir(), WithAllowLocalRepos(!tc.https))
			ctx := context.Background()
			initial, err := puller.Sync(ctx, PullRequest{SyncID: "force-sync", RepoURL: repoURL, Branch: "main", PAT: pat})
			if err != nil {
				t.Fatalf("Sync(initial) error = %v", err)
			}
			assertShallowSingleCommit(t, initial.WorkDir, "main")

			// 1. Force-push an amended commit (history rewrite, same parent).
			runGit(t, repo.work, "rm", "old-b.yaml")
			if err := os.WriteFile(filepath.Join(repo.work, "amended.yaml"), []byte("amended: true\n"), 0o640); err != nil {
				t.Fatal(err)
			}
			runGit(t, repo.work, "add", "-A")
			runGit(t, repo.work, "commit", "--amend", "-m", "amended commit")
			runGit(t, repo.work, "push", "--force", "origin", "main")
			amendedSHA := runGit(t, repo.work, "rev-parse", "HEAD")

			res, err := puller.Sync(ctx, PullRequest{SyncID: "force-sync", RepoURL: repoURL, Branch: "main", PAT: pat})
			if err != nil {
				t.Fatalf("Sync(amended force-push) error = %v", err)
			}
			if res.CommitSHA != amendedSHA {
				t.Fatalf("amended commit = %q, want %q", res.CommitSHA, amendedSHA)
			}
			assertShallowSingleCommit(t, res.WorkDir, "main")
			if _, err := os.Stat(filepath.Join(res.WorkDir, "old-b.yaml")); !os.IsNotExist(err) {
				t.Fatalf("old-b.yaml survived amended force-push: %v", err)
			}
			if _, err := os.Stat(filepath.Join(res.WorkDir, "amended.yaml")); err != nil {
				t.Fatalf("amended.yaml missing after force-push: %v", err)
			}

			// 2. Force-push a completely unrelated orphan branch history.
			orphanSHA := repo.forcePushOrphan(t, map[string]string{"orphan.yaml": "rewritten: true\n"})
			res, err = puller.Sync(ctx, PullRequest{SyncID: "force-sync", RepoURL: repoURL, Branch: "main", PAT: pat})
			if err != nil {
				t.Fatalf("Sync(orphan force-push) error = %v", err)
			}
			if res.CommitSHA != orphanSHA {
				t.Fatalf("orphan commit = %q, want %q", res.CommitSHA, orphanSHA)
			}
			assertShallowSingleCommit(t, res.WorkDir, "main")
			for _, stale := range []string{"old-a.yaml", "old-b.yaml", "shared.yaml", "amended.yaml"} {
				if _, err := os.Stat(filepath.Join(res.WorkDir, stale)); !os.IsNotExist(err) {
					t.Fatalf("stale file %s survived orphan force-push: %v", stale, err)
				}
			}
			if _, err := os.Stat(filepath.Join(res.WorkDir, "orphan.yaml")); err != nil {
				t.Fatalf("orphan.yaml missing after orphan force-push: %v", err)
			}

			// 3. Delete and recreate the remote branch pointing to a new commit.
			runGit(t, repo.bare, "update-ref", "-d", "refs/heads/main")
			recreatedSHA := repo.forcePushOrphan(t, map[string]string{"recreated.yaml": "branch: recreated\n"})
			res, err = puller.Sync(ctx, PullRequest{SyncID: "force-sync", RepoURL: repoURL, Branch: "main", PAT: pat})
			if err != nil {
				t.Fatalf("Sync(recreated branch) error = %v", err)
			}
			if res.CommitSHA != recreatedSHA {
				t.Fatalf("recreated commit = %q, want %q", res.CommitSHA, recreatedSHA)
			}
			if _, err := os.Stat(filepath.Join(res.WorkDir, "orphan.yaml")); !os.IsNotExist(err) {
				t.Fatalf("orphan.yaml survived branch recreation: %v", err)
			}
			if _, err := os.Stat(filepath.Join(res.WorkDir, "recreated.yaml")); err != nil {
				t.Fatalf("recreated.yaml missing after branch recreation: %v", err)
			}
		})
	}
}

func TestPullerChangedRemoteURLReclones(t *testing.T) {
	first := newTestRepo(t)
	first.commit(t, map[string]string{"first.yaml": "version: 1\n"})
	second := newTestRepo(t)
	secondSHA := second.commit(t, map[string]string{"second.yaml": "version: 1\n"})

	puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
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

func TestPullerFileURLSchemeSupported(t *testing.T) {
	repo := newTestRepo(t)
	sha := repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
	result, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "file-scheme",
		RepoURL: "file://" + repo.bare,
		Branch:  "main",
	})
	if err != nil {
		t.Fatalf("Sync(file://) error = %v", err)
	}
	if result.CommitSHA != sha {
		t.Fatalf("file:// commit = %q, want %q", result.CommitSHA, sha)
	}
	assertShallowSingleCommit(t, result.WorkDir, "main")
}

func TestPullerFailedCloneRemovesPartialWorkspace(t *testing.T) {
	dataDir := t.TempDir()
	puller := NewPuller(dataDir, WithAllowLocalRepos(true))
	_, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "bad-clone",
		RepoURL: filepath.Join(t.TempDir(), "does-not-exist.git"),
		Branch:  "main",
	})
	if err == nil || !errors.Is(err, ErrCommandFailed) {
		t.Fatalf("Sync(missing repo) error = %v, want ErrCommandFailed", err)
	}
	workDir, _ := puller.WorkspacePath("bad-clone")
	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Fatalf("failed clone left partial workspace behind: %v", statErr)
	}
}

func TestPullerSymlinkRejectedFailClosed(t *testing.T) {
	t.Run("initial clone with symlink", func(t *testing.T) {
		repo := newTestRepo(t)
		repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
		repo.commitSymlink(t, "nested/escape.yaml", "/etc/passwd")

		puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
		_, err := puller.Sync(context.Background(), PullRequest{
			SyncID:  "sym-clone",
			RepoURL: repo.bare,
			Branch:  "main",
		})
		if err == nil || !errors.Is(err, ErrCommandFailed) {
			t.Fatalf("Sync(symlink repo) error = %v, want ErrCommandFailed", err)
		}
		if !strings.Contains(strings.ToLower(err.Error()), "symbolic link") {
			t.Fatalf("error = %q, want symbolic link rejection message", err.Error())
		}
		workDir, _ := puller.WorkspacePath("sym-clone")
		if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
			t.Fatalf("workspace not deleted after symlink rejection: %v", statErr)
		}
	})

	t.Run("incremental fetch introducing symlink", func(t *testing.T) {
		repo := newTestRepo(t)
		repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})

		puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
		if _, err := puller.Sync(context.Background(), PullRequest{
			SyncID:  "sym-update",
			RepoURL: repo.bare,
			Branch:  "main",
		}); err != nil {
			t.Fatalf("initial clean Sync error = %v", err)
		}

		repo.commitSymlink(t, "link.yaml", "/etc/hosts")
		_, err := puller.Sync(context.Background(), PullRequest{
			SyncID:  "sym-update",
			RepoURL: repo.bare,
			Branch:  "main",
		})
		if err == nil || !errors.Is(err, ErrCommandFailed) {
			t.Fatalf("Sync(symlink update) error = %v, want ErrCommandFailed", err)
		}
		workDir, _ := puller.WorkspacePath("sym-update")
		if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
			t.Fatalf("workspace not deleted after symlink update rejection: %v", statErr)
		}
	})
}

func TestPullerIgnoresGlobalGitConfig(t *testing.T) {
	fakeHome := t.TempDir()
	poisoned := "[url \"https://poisoned.invalid/\"]\n\tinsteadOf = https://\n[credential]\n\thelper = !sh -c 'exit 99'\n"
	if err := os.WriteFile(filepath.Join(fakeHome, ".gitconfig"), []byte(poisoned), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)

	repo := newTestRepo(t)
	sha := repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	const pat = "ghp_global_cfg_secret_1234567890"
	var authSeen atomic.Bool
	ts := startHTTPSGitServer(t, repo, pat, &authSeen, nil)

	puller := NewPuller(t.TempDir())
	res, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "isolated-cfg",
		RepoURL: ts.URL + "/repo.git",
		Branch:  "main",
		PAT:     pat,
	})
	if err != nil {
		t.Fatalf("Sync with poisoned ~/.gitconfig failed: %v", err)
	}
	if res.CommitSHA != sha || !authSeen.Load() {
		t.Fatalf("res = %+v, authSeen = %v; want sha %s and authSeen=true", res, authSeen.Load(), sha)
	}
}

func TestPullerRejectsUnsupportedSSHTransportInSync(t *testing.T) {
	puller := NewPuller(t.TempDir())
	_, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "ssh-sync",
		RepoURL: "ssh://git@example.com/org/repo.git",
		Branch:  "main",
	})
	if err == nil || !errors.Is(err, ErrUnsafeRepoURL) {
		t.Fatalf("Sync(ssh://) error = %v, want ErrUnsafeRepoURL", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "ssh") || !strings.Contains(strings.ToLower(err.Error()), "https") {
		t.Fatalf("Sync(ssh://) error = %q, want clear ssh/https guidance", err.Error())
	}
}

func TestPullerErrorChainAndRecloneClassification(t *testing.T) {
	const pat = "ghp_error_chain_secret_123456"
	bg := context.Background()

	// wrapCommandError must preserve both redacted Error() text and errors.Is chain.
	authErr := wrapCommandError(bg, "fetch", transport.ErrAuthenticationRequired, pat)
	if !errors.Is(authErr, ErrCommandFailed) || !errors.Is(authErr, transport.ErrAuthenticationRequired) {
		t.Fatalf("wrapped auth error lost chain: %v", authErr)
	}
	if shouldFallbackToReclone(bg, authErr) {
		t.Fatal("shouldFallbackToReclone returned true for ErrAuthenticationRequired")
	}

	emptyErr := wrapCommandError(bg, "fetch", transport.ErrEmptyRemoteRepository, pat)
	if !errors.Is(emptyErr, transport.ErrEmptyRemoteRepository) || shouldFallbackToReclone(bg, emptyErr) {
		t.Fatalf("empty remote error incorrectly classified for reclone: %v", emptyErr)
	}

	notFoundErr := wrapCommandError(bg, "fetch", transport.ErrRepositoryNotFound, pat)
	if !errors.Is(notFoundErr, transport.ErrRepositoryNotFound) || shouldFallbackToReclone(bg, notFoundErr) {
		t.Fatalf("not found error incorrectly classified for reclone: %v", notFoundErr)
	}

	secretWrapped := wrapCommandError(bg, "fetch", errors.Join(transport.ErrAuthorizationFailed, errors.New("Authorization: Bearer "+pat)), pat)
	if !errors.Is(secretWrapped, transport.ErrAuthorizationFailed) {
		t.Fatalf("secretWrapped lost ErrAuthorizationFailed: %v", secretWrapped)
	}
	if strings.Contains(secretWrapped.Error(), pat) {
		t.Fatalf("secretWrapped leaked PAT: %s", secretWrapped.Error())
	}
	if shouldFallbackToReclone(bg, secretWrapped) {
		t.Fatal("shouldFallbackToReclone returned true for ErrAuthorizationFailed")
	}

	// Sentinel text without wrapped error still rejects "remote repository is empty".
	if shouldFallbackToReclone(bg, errors.New("git fetch: remote repository is empty")) {
		t.Fatal("shouldFallbackToReclone returned true for 'remote repository is empty'")
	}

	// Shallow/force/missing-object errors trigger Depth:1 reclone fallback.
	for _, err := range []error{
		wrapCommandError(bg, "fetch", plumbing.ErrObjectNotFound, pat),
		wrapCommandError(bg, "fetch", plumbing.ErrReferenceNotFound, pat),
		errors.New("git fetch: shallow update not allowed"),
		errors.New("git fetch: non-fast-forward"),
		errors.New("git fetch: unexpected want"),
	} {
		if !shouldFallbackToReclone(bg, err) {
			t.Fatalf("shouldFallbackToReclone(%v) = false, want true", err)
		}
	}
}

func TestPullerCanceledContextStopsBeforeWorkspaceCreation(t *testing.T) {
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := puller.Sync(ctx, PullRequest{
		SyncID:  "canceled-sync",
		RepoURL: repo.bare,
		Branch:  "main",
	})
	if err == nil || !errors.Is(err, ErrCommandFailed) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Sync(canceled) error = %v, want ErrCommandFailed + context.Canceled", err)
	}
	workDir, _ := puller.WorkspacePath("canceled-sync")
	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Fatalf("canceled Sync created workspace %s: %v", workDir, statErr)
	}
}

func TestPullerUpgradesLegacyGitCLIWorkspace(t *testing.T) {
	repo := newTestRepo(t)
	firstSHA := repo.commit(t, map[string]string{
		"old.yaml":  "version: 1\n",
		"keep.yaml": "version: 1\n",
	})

	dataDir := t.TempDir()
	workDir := filepath.Join(dataDir, "gitops", "cli-upgrade")
	if err := os.MkdirAll(filepath.Dir(workDir), 0o750); err != nil {
		t.Fatal(err)
	}
	// Simulate v0.1.2 git-CLI shallow clone + fetch without refs/remotes/origin/main.
	runGit(t, dataDir,
		"-c", "protocol.ext.allow=never",
		"-c", "core.symlinks=false",
		"-c", "core.hooksPath=/dev/null",
		"clone", "--depth=1", "--branch", "main", "--", repo.bare, workDir,
	)
	runGit(t, workDir,
		"-c", "protocol.ext.allow=never",
		"-c", "core.symlinks=false",
		"-c", "core.hooksPath=/dev/null",
		"fetch", "--depth=1", "--force", "--", "origin", "main",
	)
	runGit(t, workDir, "reset", "--hard", "FETCH_HEAD")
	if got := runGit(t, workDir, "rev-parse", "HEAD"); got != firstSHA {
		t.Fatalf("legacy workspace HEAD = %s, want %s", got, firstSHA)
	}

	secondSHA := repo.commit(t, map[string]string{
		"new.yaml": "version: 2\n",
	}, "old.yaml")

	puller := NewPuller(dataDir, WithAllowLocalRepos(true))
	res, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "cli-upgrade",
		RepoURL: repo.bare,
		Branch:  "main",
	})
	if err != nil {
		t.Fatalf("Sync(upgrade legacy CLI workspace) error = %v", err)
	}
	if res.CommitSHA != secondSHA {
		t.Fatalf("upgraded commit = %q, want %q", res.CommitSHA, secondSHA)
	}
	assertShallowSingleCommit(t, res.WorkDir, "main")
	if _, err := os.Stat(filepath.Join(res.WorkDir, "old.yaml")); !os.IsNotExist(err) {
		t.Fatalf("old.yaml remained after upgrading legacy CLI workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res.WorkDir, "new.yaml")); err != nil {
		t.Fatalf("new.yaml missing after upgrading legacy CLI workspace: %v", err)
	}
}

func TestPullerEndToEndTokenLeakRejectedBeforeFetch(t *testing.T) {
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	const pat = "ghp_poisoned_cfg_secret_2026"
	var hits atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "should not be reached", http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)
	client.InstallProtocol("https", githttp.NewClient(ts.Client()))
	t.Cleanup(func() { client.InstallProtocol("https", githttp.DefaultClient) })

	// Seed a workspace using the real local repo URL matching repoURL.
	puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
	initial, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "poisoned-sync",
		RepoURL: repo.bare,
		Branch:  "main",
	})
	if err != nil {
		t.Fatalf("initial Sync error = %v", err)
	}
	cfgPath := filepath.Join(initial.WorkDir, ".git", "config")
	existing, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	poisoned := string(existing) + "\n[http]\n\textraHeader = Authorization: Bearer " + pat + "\n"
	if err := os.WriteFile(cfgPath, []byte(poisoned), 0o600); err != nil {
		t.Fatal(err)
	}

	// Poisoned workspace must fail immediately with ErrTokenLeak (even with
	// empty PAT) and be deleted before any remote fetch happens.
	_, err = puller.Sync(context.Background(), PullRequest{
		SyncID:  "poisoned-sync",
		RepoURL: ts.URL + "/repo.git",
		Branch:  "main",
	})
	if !errors.Is(err, ErrTokenLeak) {
		t.Fatalf("Sync(poisoned .git/config) error = %v, want ErrTokenLeak", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("Sync reached remote %d time(s) despite poisoned .git/config", hits.Load())
	}
	if _, statErr := os.Stat(initial.WorkDir); !os.IsNotExist(statErr) {
		t.Fatalf("poisoned workspace was not removed: %v", statErr)
	}
}

func TestPullerRejectsFlagInjectionAndUnsafeIDs(t *testing.T) {
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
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

func TestPullerConcurrentSameSyncAndParallelDifferentSyncs(t *testing.T) {
	repo := newTestRepo(t)
	sha := repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
	ctx := context.Background()

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers*2)
	results := make(chan PullResult, workers*2)
	for i := 0; i < workers; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			result, err := puller.Sync(ctx, PullRequest{SyncID: "shared", RepoURL: repo.bare, Branch: "main"})
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}()
		go func(idx int) {
			defer wg.Done()
			id := "parallel-" + string(rune('a'+idx))
			result, err := puller.Sync(ctx, PullRequest{SyncID: id, RepoURL: repo.bare, Branch: "main"})
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}(i)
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
	if count != workers*2 {
		t.Fatalf("successful concurrent pulls = %d, want %d", count, workers*2)
	}
}

func TestPullerPATTransientHeaderNotPersisted(t *testing.T) {
	repo := newTestRepo(t)
	sha := repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	const pat = "ghp_super_secret_pat_123456"
	var authSeen atomic.Bool
	var sawHeader atomic.Value
	ts := startHTTPSGitServer(t, repo, pat, &authSeen, &sawHeader)

	puller := NewPuller(t.TempDir())
	result, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "pat-sync",
		RepoURL: ts.URL + "/repo.git",
		Branch:  "main",
		PAT:     pat,
	})
	if err != nil {
		t.Fatalf("Sync(PAT) error = %v", err)
	}
	if result.CommitSHA != sha {
		t.Fatalf("commit = %q, want %q", result.CommitSHA, sha)
	}
	if !authSeen.Load() {
		t.Fatal("HTTPS server did not receive in-memory BasicAuth PAT")
	}
	wantHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(httpBasicAuthUsername+":"+pat))
	if got, _ := sawHeader.Load().(string); got != wantHeader {
		t.Fatalf("HTTPS Authorization header mismatch (received=%v)", got != "")
	}

	// Incremental fetch must continue using in-memory PAT and never persist it.
	sha2 := repo.commit(t, map[string]string{"bundle.yaml": "version: 2\n"})
	result, err = puller.Sync(context.Background(), PullRequest{
		SyncID:  "pat-sync",
		RepoURL: ts.URL + "/repo.git",
		Branch:  "main",
		PAT:     pat,
	})
	if err != nil {
		t.Fatalf("Sync(PAT fetch) error = %v", err)
	}
	if result.CommitSHA != sha2 {
		t.Fatalf("second commit = %q, want %q", result.CommitSHA, sha2)
	}

	configBytes, err := os.ReadFile(filepath.Join(result.WorkDir, ".git", "config"))
	if err != nil {
		t.Fatalf("read .git/config: %v", err)
	}
	configText := string(configBytes)
	lowerConfig := strings.ToLower(configText)
	encoded := base64.StdEncoding.EncodeToString([]byte(httpBasicAuthUsername + ":" + pat))
	if strings.Contains(configText, pat) ||
		strings.Contains(configText, encoded) ||
		strings.Contains(lowerConfig, "extraheader") ||
		strings.Contains(lowerConfig, "authorization") {
		t.Fatalf(".git/config persisted credentials:\n%s", configText)
	}
}

func TestPullerPATScrubbedFromErrors(t *testing.T) {
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	const (
		serverPAT = "ghp_server_expected_pat_987654"
		wrongPAT  = "ghp_error_secret_987654"
	)
	ts := startHTTPSGitServer(t, repo, serverPAT, nil, nil)

	puller := NewPuller(t.TempDir())
	_, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "pat-error",
		RepoURL: ts.URL + "/repo.git",
		Branch:  "main",
		PAT:     wrongPAT,
	})
	if err == nil {
		t.Fatal("Sync with wrong PAT succeeded, want error")
	}
	if !errors.Is(err, ErrCommandFailed) {
		t.Fatalf("error = %v, want ErrCommandFailed", err)
	}
	message := err.Error()
	if !strings.Contains(strings.ToLower(message), "auth") && !strings.Contains(message, "401") {
		t.Fatalf("expected authentication error from HTTPS server, got: %s", message)
	}
	for _, secret := range []string{
		serverPAT,
		wrongPAT,
		basicAuthEncoded(wrongPAT),
		basicAuthEncoded(serverPAT),
	} {
		if strings.Contains(message, secret) {
			t.Fatalf("error leaked secret: %s", message)
		}
	}

	// SanitizeError must also scrub exact PAT and encoded BasicAuth.
	rawErr := errors.New("fatal: Authorization: Basic " + basicAuthEncoded(wrongPAT) + " token=" + wrongPAT)
	sanitized := SanitizeError(rawErr, wrongPAT)
	if strings.Contains(sanitized.Error(), wrongPAT) || strings.Contains(sanitized.Error(), basicAuthEncoded(wrongPAT)) {
		t.Fatalf("SanitizeError leaked secret: %s", sanitized.Error())
	}
	if !strings.Contains(sanitized.Error(), "***") {
		t.Fatalf("SanitizeError did not mask secret: %s", sanitized.Error())
	}
}

func TestVerifyNoTokenLeakDetectsPersistedCredentials(t *testing.T) {
	const pat = "ghp_leak_detector_secret_12345"
	for _, tc := range []struct {
		name   string
		config string
		want   bool
	}{
		{"clean", "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://example.com/repo.git\n", false},
		{"url contains authorization", "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://example.com/authorization/extraheader/repo.git\n", false},
		{"plaintext pat", "[remote \"origin\"]\n\turl = https://" + pat + "@example.com/repo.git\n", true},
		{"basic encoded", "[http]\n\tval = " + basicAuthEncoded(pat) + "\n", true},
		{"extraHeader", "[http]\n\textraHeader = something\n", true},
		{"scoped extraHeader", "[http \"https://example.com\"]\n\textraHeader = something\n", true},
		{"authorization", "[http]\n\tAuthorization = Basic abc\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			err := verifyNoTokenLeak(dir, pat)
			if tc.want && !errors.Is(err, ErrTokenLeak) {
				t.Fatalf("verifyNoTokenLeak() = %v, want ErrTokenLeak", err)
			}
			if !tc.want && err != nil {
				t.Fatalf("verifyNoTokenLeak() = %v, want nil", err)
			}
		})
	}
}

func TestPullerCleanupRemovesOnlyTargetWorkspace(t *testing.T) {
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	puller := NewPuller(t.TempDir(), WithAllowLocalRepos(true))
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
	t.Parallel()
	for _, raw := range []string{
		"https://[::1]/repo.git",
		"https://example.com/repo.git",
		"git://example.com/repo.git",
		"file:///tmp/repo.git",
		"/tmp/local-repo.git",
		"relative/local-repo.git",
	} {
		if got, err := ValidateRepoURL(raw, true); err != nil || got != raw {
			t.Fatalf("ValidateRepoURL(%q, true) = %q, %v; want accepted", raw, got, err)
		}
	}
	for _, raw := range []string{
		"ext::sh -c id",
		"fd::3",
		"git@example.com:org/repo.git",
		"ftp://example.com/repo.git",
		"http://example.com/repo.git",
		"https://user:pass@example.com/repo.git",
		"ssh://git@example.com/repo.git",
		"ssh://example.com/repo.git",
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
		if _, err := ValidateRepoURL(raw, true); err == nil || !errors.Is(err, ErrUnsafeRepoURL) {
			t.Fatalf("ValidateRepoURL(%q, true) error = %v, want ErrUnsafeRepoURL", raw, err)
		}
	}
}

func TestLocalRepoPathsRequireExplicitOptIn(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"/tmp/local-repo.git", "file:///tmp/repo.git", "relative/repo"} {
		if _, err := ValidateRepoURL(raw, false); err == nil || !errors.Is(err, ErrUnsafeRepoURL) {
			t.Fatalf("ValidateRepoURL(%q, false) error = %v, want ErrUnsafeRepoURL", raw, err)
		}
		if _, err := ValidateRepoURL(raw, true); err != nil {
			t.Fatalf("ValidateRepoURL(%q, true) error = %v", raw, err)
		}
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

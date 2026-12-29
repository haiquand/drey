// Package git implements safe, shallow, in-process Git pulls for GitOps sync
// sources using github.com/go-git/go-git/v5.
//
// Supported transports are HTTPS (with optional PAT passed strictly in memory
// via HTTP BasicAuth), git://, and (when explicitly enabled via
// WithAllowLocalRepos / ValidateRepoURL) local filesystem paths or file:// URLs.
// SSH transport is not supported.
//
// HTTPS and git:// use pure-Go in-process go-git transports with no git CLI
// subprocess. Local filesystem paths and file:// URLs use go-git's file
// transport, which invokes the host git-upload-pack binary with explicit
// argument slices (no shell interpolation); local pulls are therefore
// unavailable inside container images that omit git.
//
// A per-sync mutex serialises concurrent pulls of the same sync while different
// syncs may run in parallel, personal access tokens are never embedded in
// remote URLs or persisted to .git/config, repository hooks and global/system
// git configuration are never executed, and symbolic links are rejected
// fail-closed before and after checkout.
package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	formatcfg "github.com/go-git/go-git/v5/plumbing/format/config"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"github.com/haiquand/drey/internal/redact"
)

// EnvAllowLocalRepos is the server environment variable name that gates local
// filesystem and file:// repository paths. Callers parse it in config and pass
// the resulting boolean explicitly via WithAllowLocalRepos / ValidateRepoURL.
const EnvAllowLocalRepos = "DREY_GITOPS_ALLOW_LOCAL_REPOS"

const (
	// httpBasicAuthUsername is the standard token username used with HTTPS PAT
	// BasicAuth in memory. It is accepted by GitHub, GitLab, Gitea/Forgejo, and
	// generic Git smart HTTP servers without embedding credentials in URLs.
	httpBasicAuthUsername = "x-access-token"
	originRemoteName      = "origin"
)

// Package errors. Messages never include tokens, auth headers or embedded
// repository credentials.
var (
	// ErrInvalidRequest reports an empty or malformed pull request field.
	ErrInvalidRequest = errors.New("gitops git: invalid request")
	// ErrUnsafeSyncID reports a sync id that could escape the workspace root.
	ErrUnsafeSyncID = errors.New("gitops git: unsafe sync id")
	// ErrUnsafeRepoURL reports a repository URL that is flag-like, embeds
	// credentials, or uses an unsupported scheme/transport.
	ErrUnsafeRepoURL = errors.New("gitops git: unsafe repository url")
	// ErrUnsafeBranch reports an empty or flag-like branch name.
	ErrUnsafeBranch = errors.New("gitops git: unsafe branch")
	// ErrCommandFailed reports a failed Git operation with sanitized output.
	ErrCommandFailed = errors.New("gitops git: command failed")
	// ErrTokenLeak reports a defensive check that found a PAT or auth header
	// persisted in .git/config.
	ErrTokenLeak = errors.New("gitops git: credential persisted in git config")
)

// PullRequest describes one shallow pull of a sync repository.
type PullRequest struct {
	SyncID  string
	RepoURL string
	Branch  string
	// PAT is a transient personal access token. It is never persisted or
	// included in returned errors or logs.
	PAT string
}

// PullResult is the workspace and commit checked out by a successful pull.
type PullResult struct {
	WorkDir   string
	CommitSHA string
}

// Puller owns GitOps working trees under DataDir/gitops/<sync-id>.
type Puller struct {
	// DataDir is the Drey data directory. Working trees live under
	// DataDir/gitops/<sync-id>.
	DataDir string

	allowLocalRepos bool

	logger *slog.Logger
	mu     sync.Mutex
	locks  map[string]*sync.Mutex
}

// PullerOption customises a Puller.
type PullerOption func(*Puller)

// WithLogger injects a logger used for DEBUG-level sanitized Git operation
// traces (git.clone, git.fetch, git.reset). A nil logger disables tracing.
func WithLogger(logger *slog.Logger) PullerOption {
	return func(p *Puller) {
		if p != nil {
			p.logger = logger
		}
	}
}

// WithAllowLocalRepos controls whether local filesystem paths and file:// URLs
// are accepted by Puller.Sync. It defaults to false (fail-closed).
func WithAllowLocalRepos(allow bool) PullerOption {
	return func(p *Puller) {
		if p != nil {
			p.allowLocalRepos = allow
		}
	}
}

// NewPuller creates an in-process Puller rooted at dataDir.
func NewPuller(dataDir string, opts ...PullerOption) *Puller {
	p := &Puller{DataDir: dataDir}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

func (p *Puller) lockFor(syncID string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.locks == nil {
		p.locks = make(map[string]*sync.Mutex)
	}
	lock := p.locks[syncID]
	if lock == nil {
		lock = &sync.Mutex{}
		p.locks[syncID] = lock
	}
	return lock
}

// ValidateSyncID rejects ids that could escape DataDir/gitops.
func ValidateSyncID(syncID string) (string, error) {
	if syncID == "" || strings.TrimSpace(syncID) != syncID {
		return "", fmt.Errorf("%w: sync id must be non-empty without surrounding whitespace", ErrUnsafeSyncID)
	}
	if syncID == "." || syncID == ".." || strings.Contains(syncID, "..") {
		return "", fmt.Errorf("%w: sync id must not contain path traversal", ErrUnsafeSyncID)
	}
	if filepath.IsAbs(syncID) || filepath.VolumeName(syncID) != "" ||
		strings.ContainsAny(syncID, `/\`) {
		return "", fmt.Errorf("%w: sync id must not contain path separators", ErrUnsafeSyncID)
	}
	for i := 0; i < len(syncID); i++ {
		if syncID[i] < 0x20 || syncID[i] == 0x7f {
			return "", fmt.Errorf("%w: sync id must not contain control characters", ErrUnsafeSyncID)
		}
	}
	return syncID, nil
}

func validateLocalRepoPath(path string, allowLocalRepos bool) (string, error) {
	if !allowLocalRepos {
		return "", fmt.Errorf("%w: local repository paths are disabled; set %s=true to enable them", ErrUnsafeRepoURL, EnvAllowLocalRepos)
	}
	return path, nil
}

// ValidateRepoURL validates a Git repository URL or local path. It rejects
// flag-like values, embedded credentials, git remote-helper syntax, unsupported
// schemes and control characters. Local filesystem paths and file:// URLs are
// only accepted when allowLocalRepos is true.
func ValidateRepoURL(raw string, allowLocalRepos bool) (string, error) {
	repoURL := strings.TrimSpace(raw)
	if repoURL == "" {
		return "", fmt.Errorf("%w: repository url must not be empty", ErrUnsafeRepoURL)
	}
	if strings.HasPrefix(repoURL, "-") {
		return "", fmt.Errorf("%w: repository url must not start with '-'", ErrUnsafeRepoURL)
	}
	for i := 0; i < len(repoURL); i++ {
		if repoURL[i] < 0x20 || repoURL[i] == 0x7f {
			return "", fmt.Errorf("%w: repository url must not contain control characters", ErrUnsafeRepoURL)
		}
	}
	if strings.Contains(repoURL, "://") {
		parsed, err := url.Parse(repoURL)
		if err != nil {
			// Do not echo the raw URL: it may carry credentials.
			return "", fmt.Errorf("%w: repository url is not a valid URL", ErrUnsafeRepoURL)
		}
		if parsed.Scheme == "" {
			return "", fmt.Errorf("%w: repository url must include a scheme", ErrUnsafeRepoURL)
		}
		if hostStartsWithDash(parsed.Host) || hostStartsWithDash(parsed.Hostname()) {
			return "", fmt.Errorf("%w: repository url host must not start with '-'", ErrUnsafeRepoURL)
		}
		switch strings.ToLower(parsed.Scheme) {
		case "https", "git":
			if parsed.User != nil {
				return "", fmt.Errorf("%w: repository url must not embed credentials", ErrUnsafeRepoURL)
			}
		case "ssh":
			return "", fmt.Errorf("%w: ssh transport is not supported; use https with a PAT, or git://; local paths require %s=true", ErrUnsafeRepoURL, EnvAllowLocalRepos)
		case "file":
			if parsed.User != nil {
				return "", fmt.Errorf("%w: repository url must not embed credentials", ErrUnsafeRepoURL)
			}
			if parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost") {
				return "", fmt.Errorf("%w: file repository url must not name a remote host", ErrUnsafeRepoURL)
			}
			if !filepath.IsAbs(parsed.Path) || strings.TrimSpace(parsed.Path) == "" {
				return "", fmt.Errorf("%w: file repository url must use an absolute path", ErrUnsafeRepoURL)
			}
			return validateLocalRepoPath(repoURL, allowLocalRepos)
		default:
			return "", fmt.Errorf("%w: repository url scheme %q is not allowed (use https, git or a local path)", ErrUnsafeRepoURL, strings.ToLower(parsed.Scheme))
		}
		if parsed.Hostname() == "" {
			return "", fmt.Errorf("%w: repository url must include a host", ErrUnsafeRepoURL)
		}
		return repoURL, nil
	}
	// Non-scheme forms: reject git remote-helper syntax ("ext::...", "fd::...")
	// before handling local filesystem paths. IPv6 literals only occur inside
	// scheme URLs (handled above), so "::" here is always a remote helper.
	if strings.Contains(repoURL, "::") {
		return "", fmt.Errorf("%w: repository url must not use git remote-helper syntax", ErrUnsafeRepoURL)
	}
	// Local filesystem paths are gated by DREY_GITOPS_ALLOW_LOCAL_REPOS.
	if isWindowsAbsoluteURLPath(repoURL) {
		return validateLocalRepoPath(repoURL, allowLocalRepos)
	}
	if strings.Contains(repoURL, ":") {
		return "", fmt.Errorf("%w: repository url must use https, git or a local filesystem path", ErrUnsafeRepoURL)
	}
	return validateLocalRepoPath(repoURL, allowLocalRepos)
}

// hostStartsWithDash rejects host forms that normalize to an option-like value
// starting with '-' (for example https://-evil/repo.git or bracket-wrapped hosts).
func hostStartsWithDash(value string) bool {
	host := strings.TrimSpace(value)
	host = strings.TrimPrefix(host, "[")
	if idx := strings.IndexByte(host, ']'); idx >= 0 {
		host = host[:idx]
	}
	return strings.HasPrefix(host, "-")
}

func isWindowsAbsoluteURLPath(value string) bool {
	if len(value) < 3 {
		return false
	}
	c := value[0]
	return ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) &&
		value[1] == ':' && (value[2] == '\\' || value[2] == '/')
}

// ValidateBranch validates a Git branch name, rejecting empty, flag-like,
// whitespace/control-containing, traversal and refspec-unsafe values.
func ValidateBranch(raw string) (string, error) {
	return validateBranch(raw)
}

func validateBranch(raw string) (string, error) {
	branch := raw
	if branch == "" {
		return "", fmt.Errorf("%w: branch must not be empty", ErrUnsafeBranch)
	}
	if branch != strings.TrimSpace(branch) {
		return "", fmt.Errorf("%w: branch must not contain surrounding whitespace", ErrUnsafeBranch)
	}
	if len(branch) > 255 {
		return "", fmt.Errorf("%w: branch is too long", ErrUnsafeBranch)
	}
	if strings.HasPrefix(branch, "-") {
		return "", fmt.Errorf("%w: branch must not start with '-'", ErrUnsafeBranch)
	}
	for i := 0; i < len(branch); i++ {
		c := branch[i]
		if c < 0x21 || c == 0x7f {
			return "", fmt.Errorf("%w: branch must not contain whitespace or control characters", ErrUnsafeBranch)
		}
		switch c {
		case '~', '^', ':', '?', '*', '[', '\\', '+', '@':
			return "", fmt.Errorf("%w: branch contains characters that are not refspec-safe", ErrUnsafeBranch)
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' || c == '/') {
			return "", fmt.Errorf("%w: branch contains characters that are not refspec-safe", ErrUnsafeBranch)
		}
	}
	if branch == "@" || strings.Contains(branch, "..") || strings.Contains(branch, "//") ||
		strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") ||
		strings.HasSuffix(branch, ".") || strings.HasSuffix(branch, ".lock") {
		return "", fmt.Errorf("%w: branch is not a valid ref name", ErrUnsafeBranch)
	}
	for _, segment := range strings.Split(branch, "/") {
		if segment == "" || segment == "." || segment == ".." ||
			strings.HasPrefix(segment, ".") || strings.HasSuffix(segment, ".lock") ||
			strings.HasSuffix(segment, ".") {
			return "", fmt.Errorf("%w: branch is not a valid ref name", ErrUnsafeBranch)
		}
	}
	return branch, nil
}

func validatePAT(pat string) error {
	if strings.ContainsAny(pat, "\r\n\x00") {
		return fmt.Errorf("%w: token must not contain control characters", ErrInvalidRequest)
	}
	return nil
}

// WorkspacePath returns the validated working directory for syncID.
func (p *Puller) WorkspacePath(syncID string) (string, error) {
	id, err := ValidateSyncID(syncID)
	if err != nil {
		return "", err
	}
	if p == nil || strings.TrimSpace(p.DataDir) == "" {
		return "", fmt.Errorf("%w: data dir must not be empty", ErrInvalidRequest)
	}
	return filepath.Join(p.DataDir, "gitops", id), nil
}

// Cleanup removes a sync's working tree. It never touches any other sync's
// workspace.
func (p *Puller) Cleanup(syncID string) error {
	workDir, err := p.WorkspacePath(syncID)
	if err != nil {
		return err
	}
	lock := p.lockFor(syncID)
	lock.Lock()
	defer lock.Unlock()
	if err := os.RemoveAll(workDir); err != nil {
		return fmt.Errorf("gitops git: cleanup workspace: %w", err)
	}
	return nil
}

// Sync shallow-clones or updates the sync workspace and returns the checked
// out full commit SHA.
func (p *Puller) Sync(ctx context.Context, req PullRequest) (PullResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id, err := ValidateSyncID(req.SyncID)
	if err != nil {
		return PullResult{}, err
	}
	repoURL, err := ValidateRepoURL(req.RepoURL, p.allowLocalRepos)
	if err != nil {
		return PullResult{}, err
	}
	branch, err := validateBranch(req.Branch)
	if err != nil {
		return PullResult{}, err
	}
	if err := validatePAT(req.PAT); err != nil {
		return PullResult{}, err
	}
	auth, err := transportAuth(repoURL, req.PAT)
	if err != nil {
		return PullResult{}, err
	}
	workDir, err := p.WorkspacePath(id)
	if err != nil {
		return PullResult{}, err
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return PullResult{}, wrapContextError(ctxErr)
	}

	lock := p.lockFor(id)
	lock.Lock()
	defer lock.Unlock()

	if ctxErr := ctx.Err(); ctxErr != nil {
		return PullResult{}, wrapContextError(ctxErr)
	}

	parent := filepath.Join(p.DataDir, "gitops")
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return PullResult{}, fmt.Errorf("gitops git: create workspace root: %w", err)
	}

	var repo *gogit.Repository
	reclone := true
	if info, statErr := os.Lstat(workDir); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			if err := os.RemoveAll(workDir); err != nil {
				return PullResult{}, fmt.Errorf("gitops git: replace non-directory workspace: %w", err)
			}
		} else if _, gitErr := os.Lstat(filepath.Join(workDir, ".git")); gitErr == nil {
			// Check for persisted credentials or poisoned http.extraHeader
			// BEFORE reusing or fetching from an existing workspace.
			if leakErr := verifyNoTokenLeak(workDir, req.PAT); leakErr != nil {
				_ = os.RemoveAll(workDir)
				return PullResult{}, leakErr
			}
			opened, openErr := gogit.PlainOpen(workDir)
			if openErr == nil {
				currentURL, ok := originURL(opened)
				if ok && currentURL == repoURL {
					repo = opened
					reclone = false
				}
			}
			if reclone {
				if rmErr := os.RemoveAll(workDir); rmErr != nil {
					return PullResult{}, fmt.Errorf("gitops git: reset workspace for remote change: %w", rmErr)
				}
			}
		} else if rmErr := os.RemoveAll(workDir); rmErr != nil {
			return PullResult{}, fmt.Errorf("gitops git: remove partial workspace: %w", rmErr)
		}
	} else if !os.IsNotExist(statErr) {
		return PullResult{}, fmt.Errorf("gitops git: inspect workspace: %w", statErr)
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return PullResult{}, wrapContextError(ctxErr)
	}

	var commitHash plumbing.Hash
	if reclone {
		repo, commitHash, err = p.cloneAndCheckout(ctx, workDir, repoURL, branch, req.PAT, auth)
		if err != nil {
			return PullResult{}, err
		}
	} else {
		commitHash, err = p.fetchAndReset(ctx, repo, workDir, repoURL, branch, req.PAT, auth)
		if err != nil {
			if shouldFallbackToReclone(ctx, err) {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return PullResult{}, wrapContextError(ctxErr)
				}
				if rmErr := os.RemoveAll(workDir); rmErr != nil {
					return PullResult{}, fmt.Errorf("gitops git: reset workspace for reclone: %w", rmErr)
				}
				repo, commitHash, err = p.cloneAndCheckout(ctx, workDir, repoURL, branch, req.PAT, auth)
				if err != nil {
					return PullResult{}, err
				}
			} else {
				return PullResult{}, err
			}
		}
	}

	if err := verifyWorktreeNoSymlinks(ctx, workDir, req.PAT); err != nil {
		_ = os.RemoveAll(workDir)
		return PullResult{}, err
	}

	head, err := repo.Head()
	if err != nil {
		return PullResult{}, wrapCommandError(ctx, "rev-parse", err, req.PAT)
	}
	if head.Hash().IsZero() || (commitHash != plumbing.ZeroHash && head.Hash() != commitHash) {
		return PullResult{}, fmt.Errorf("%w: rev-parse HEAD returned an unexpected commit", ErrCommandFailed)
	}
	commitSHA := head.Hash().String()
	if commitSHA == "" {
		return PullResult{}, fmt.Errorf("%w: rev-parse HEAD returned an empty commit", ErrCommandFailed)
	}
	if err := verifyNoTokenLeak(workDir, req.PAT); err != nil {
		_ = os.RemoveAll(workDir)
		return PullResult{}, err
	}
	return PullResult{WorkDir: workDir, CommitSHA: commitSHA}, nil
}

func transportAuth(repoURL, pat string) (transport.AuthMethod, error) {
	if !strings.Contains(repoURL, "://") {
		return nil, nil
	}
	parsed, err := url.Parse(repoURL)
	if err != nil {
		return nil, fmt.Errorf("%w: repository url is not a valid URL", ErrUnsafeRepoURL)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		if pat == "" {
			return nil, nil
		}
		return &githttp.BasicAuth{
			Username: httpBasicAuthUsername,
			Password: pat,
		}, nil
	case "git", "file":
		return nil, nil
	default:
		return nil, fmt.Errorf("%w: repository url scheme %q is not supported", ErrUnsafeRepoURL, strings.ToLower(parsed.Scheme))
	}
}

func originURL(repo *gogit.Repository) (string, bool) {
	// Read local repository configuration only; never merge global/system config.
	cfg, err := repo.Config()
	if err != nil || cfg == nil {
		return "", false
	}
	remoteCfg := cfg.Remotes[originRemoteName]
	if remoteCfg == nil || len(remoteCfg.URLs) != 1 {
		return "", false
	}
	return remoteCfg.URLs[0], true
}

func (p *Puller) cloneAndCheckout(
	ctx context.Context,
	workDir, repoURL, branch, pat string,
	auth transport.AuthMethod,
) (*gogit.Repository, plumbing.Hash, error) {
	localRef := plumbing.NewBranchReferenceName(branch)
	cloneStart := time.Now()
	repo, err := gogit.PlainCloneContext(ctx, workDir, false, &gogit.CloneOptions{
		URL:               repoURL,
		Auth:              auth,
		RemoteName:        originRemoteName,
		ReferenceName:     localRef,
		SingleBranch:      true,
		Depth:             1,
		Tags:              gogit.NoTags,
		NoCheckout:        true,
		RecurseSubmodules: gogit.NoRecurseSubmodules,
	})
	p.logOp(ctx, "git.clone", repoURL, branch, pat, time.Since(cloneStart), err)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, plumbing.ZeroHash, wrapCommandError(ctx, "clone", err, pat)
	}

	targetHash, err := resolveCloneTargetHash(repo, branch)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, plumbing.ZeroHash, wrapCommandError(ctx, "clone", err, pat)
	}
	if err := checkCommitTreeNoSymlinks(ctx, repo, targetHash, pat); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, plumbing.ZeroHash, err
	}

	resetStart := time.Now()
	if err := checkoutAndCleanBranch(ctx, repo, branch, targetHash); err != nil {
		p.logOp(ctx, "git.reset", repoURL, branch, pat, time.Since(resetStart), err)
		_ = os.RemoveAll(workDir)
		return nil, plumbing.ZeroHash, wrapCommandError(ctx, "checkout", err, pat)
	}
	p.logOp(ctx, "git.reset", repoURL, branch, pat, time.Since(resetStart), nil)
	return repo, targetHash, nil
}

func (p *Puller) fetchAndReset(
	ctx context.Context,
	repo *gogit.Repository,
	workDir, repoURL, branch, pat string,
	auth transport.AuthMethod,
) (plumbing.Hash, error) {
	remote, err := repo.Remote(originRemoteName)
	if err != nil {
		return plumbing.ZeroHash, wrapCommandError(ctx, "fetch", err, pat)
	}
	localRef := plumbing.NewBranchReferenceName(branch)
	remoteRefName := plumbing.NewRemoteReferenceName(originRemoteName, branch)
	refSpec := config.RefSpec(fmt.Sprintf("+%s:%s", localRef, remoteRefName))

	fetchStart := time.Now()
	fetchErr := remote.FetchContext(ctx, &gogit.FetchOptions{
		RemoteName: originRemoteName,
		RefSpecs:   []config.RefSpec{refSpec},
		Depth:      1,
		Force:      true,
		Tags:       gogit.NoTags,
		Auth:       auth,
	})
	if errors.Is(fetchErr, gogit.NoErrAlreadyUpToDate) {
		fetchErr = nil
	}
	p.logOp(ctx, "git.fetch", repoURL, branch, pat, time.Since(fetchStart), fetchErr)
	if fetchErr != nil {
		return plumbing.ZeroHash, wrapCommandError(ctx, "fetch", fetchErr, pat)
	}

	targetRef, err := repo.Reference(remoteRefName, true)
	if err != nil {
		return plumbing.ZeroHash, wrapCommandError(ctx, "fetch", err, pat)
	}
	targetHash := targetRef.Hash()
	if targetHash.IsZero() {
		return plumbing.ZeroHash, fmt.Errorf("%w: git fetch: resolved empty target commit", ErrCommandFailed)
	}

	if err := checkCommitTreeNoSymlinks(ctx, repo, targetHash, pat); err != nil {
		_ = os.RemoveAll(workDir)
		return plumbing.ZeroHash, err
	}

	resetStart := time.Now()
	if err := checkoutAndCleanBranch(ctx, repo, branch, targetHash); err != nil {
		p.logOp(ctx, "git.reset", repoURL, branch, pat, time.Since(resetStart), err)
		return plumbing.ZeroHash, wrapCommandError(ctx, "reset", err, pat)
	}
	p.logOp(ctx, "git.reset", repoURL, branch, pat, time.Since(resetStart), nil)
	return targetHash, nil
}

func resolveCloneTargetHash(repo *gogit.Repository, branch string) (plumbing.Hash, error) {
	if head, err := repo.Head(); err == nil && !head.Hash().IsZero() {
		return head.Hash(), nil
	}
	remoteRefName := plumbing.NewRemoteReferenceName(originRemoteName, branch)
	if ref, err := repo.Reference(remoteRefName, true); err == nil && !ref.Hash().IsZero() {
		return ref.Hash(), nil
	}
	localRefName := plumbing.NewBranchReferenceName(branch)
	if ref, err := repo.Reference(localRefName, true); err == nil && !ref.Hash().IsZero() {
		return ref.Hash(), nil
	}
	return plumbing.ZeroHash, plumbing.ErrReferenceNotFound
}

func checkoutAndCleanBranch(ctx context.Context, repo *gogit.Repository, branch string, targetHash plumbing.Hash) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	wt, err := repo.Worktree()
	if err != nil {
		return err
	}
	localRefName := plumbing.NewBranchReferenceName(branch)
	// Point HEAD symbolically at refs/heads/<branch> at targetHash before
	// resetting so we never end up in detached-HEAD state.
	if err := repo.Storer.SetReference(plumbing.NewHashReference(localRefName, targetHash)); err != nil {
		return err
	}
	if err := repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, localRefName)); err != nil {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err := wt.Reset(&gogit.ResetOptions{
		Commit: targetHash,
		Mode:   gogit.HardReset,
	}); err != nil {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err := wt.Clean(&gogit.CleanOptions{Dir: true}); err != nil {
		return err
	}
	return nil
}

func shouldFallbackToReclone(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	// Never reclone on explicit security/symlink rejections, cancellations, or
	// credential/access errors where a second clone would either weaken safety
	// or fail identically. Because wrapCommandError preserves Unwrap chains,
	// errors.Is matches go-git sentinel errors directly.
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrUnsafeRepoURL) ||
		errors.Is(err, ErrTokenLeak) ||
		errors.Is(err, transport.ErrAuthenticationRequired) ||
		errors.Is(err, transport.ErrAuthorizationFailed) ||
		errors.Is(err, transport.ErrEmptyRemoteRepository) ||
		errors.Is(err, transport.ErrRepositoryNotFound) {
		return false
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "symbolic link") ||
		strings.Contains(lower, "authentication") ||
		strings.Contains(lower, "authorization") ||
		strings.Contains(lower, "repository not found") ||
		strings.Contains(lower, "remote repository is empty") {
		return false
	}
	if errors.Is(err, gogit.ErrForceNeeded) ||
		errors.Is(err, plumbing.ErrObjectNotFound) ||
		errors.Is(err, plumbing.ErrReferenceNotFound) {
		return true
	}
	return strings.Contains(lower, "shallow") ||
		strings.Contains(lower, "non-fast-forward") ||
		strings.Contains(lower, "unexpected want")
}

// checkCommitTreeNoSymlinks walks every tree entry reachable from commitHash
// before files are written to disk, failing closed if any symbolic link exists.
func checkCommitTreeNoSymlinks(ctx context.Context, repo *gogit.Repository, commitHash plumbing.Hash, pat string) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return wrapContextError(ctxErr)
	}
	commit, err := repo.CommitObject(commitHash)
	if err != nil {
		return wrapCommandError(ctx, "checkout", err, pat)
	}
	rootTree, err := commit.Tree()
	if err != nil {
		return wrapCommandError(ctx, "checkout", err, pat)
	}
	type frame struct {
		prefix string
		hash   plumbing.Hash
	}
	visited := make(map[plumbing.Hash]struct{})
	stack := []frame{{prefix: "", hash: rootTree.Hash}}
	for len(stack) > 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return wrapContextError(ctxErr)
		}
		curr := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, seen := visited[curr.hash]; seen {
			continue
		}
		visited[curr.hash] = struct{}{}
		tree, err := repo.TreeObject(curr.hash)
		if err != nil {
			return wrapCommandError(ctx, "checkout", err, pat)
		}
		for _, entry := range tree.Entries {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return wrapContextError(ctxErr)
			}
			entryPath := entry.Name
			if curr.prefix != "" {
				entryPath = curr.prefix + "/" + entry.Name
			}
			if entry.Mode == filemode.Symlink {
				return fmt.Errorf("%w: git checkout: repository contains disallowed symbolic link %q", ErrCommandFailed, sanitizeOutput(entryPath, pat))
			}
			if entry.Mode == filemode.Dir {
				stack = append(stack, frame{prefix: entryPath, hash: entry.Hash})
			}
		}
	}
	return nil
}

// verifyWorktreeNoSymlinks is a defense-in-depth post-checkout scan ensuring no
// symbolic link was materialized anywhere inside workDir (outside .git).
func verifyWorktreeNoSymlinks(ctx context.Context, workDir, pat string) error {
	return filepath.WalkDir(workDir, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return wrapContextError(ctxErr)
		}
		if err != nil {
			return wrapCommandError(ctx, "checkout", err, pat)
		}
		if path != workDir && d.Name() == ".git" && d.IsDir() {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			rel, relErr := filepath.Rel(workDir, path)
			if relErr != nil {
				rel = d.Name()
			}
			return fmt.Errorf("%w: git checkout: disallowed symbolic link detected in worktree: %q", ErrCommandFailed, sanitizeOutput(filepath.ToSlash(rel), pat))
		}
		return nil
	})
}

// verifyNoTokenLeak parses .git/config at key level and rejects any
// http.*.extraheader / http.*.authorization option keys as well as any exact
// PAT or BasicAuth base64 encoding anywhere in the config file. Legitimate
// remote URLs whose paths happen to contain words like "authorization" do not
// trigger false positives.
func verifyNoTokenLeak(workDir, pat string) error {
	configBytes, err := os.ReadFile(filepath.Join(workDir, ".git", "config"))
	if err != nil {
		return fmt.Errorf("gitops git: verify git config: %w", err)
	}
	configText := string(configBytes)
	if pat != "" {
		if strings.Contains(configText, pat) {
			return ErrTokenLeak
		}
		if encoded := basicAuthEncoded(pat); encoded != "" && strings.Contains(configText, encoded) {
			return ErrTokenLeak
		}
	}
	parsed := formatcfg.New()
	if err := formatcfg.NewDecoder(bytes.NewReader(configBytes)).Decode(parsed); err != nil {
		return fmt.Errorf("%w: verify git config: %s", ErrCommandFailed, sanitizeOutput(err.Error(), pat))
	}
	for _, section := range parsed.Sections {
		if !strings.EqualFold(section.Name, "http") {
			continue
		}
		for _, opt := range section.Options {
			if strings.EqualFold(opt.Key, "extraheader") || strings.EqualFold(opt.Key, "authorization") {
				return ErrTokenLeak
			}
		}
		for _, sub := range section.Subsections {
			for _, opt := range sub.Options {
				if strings.EqualFold(opt.Key, "extraheader") || strings.EqualFold(opt.Key, "authorization") {
					return ErrTokenLeak
				}
			}
		}
	}
	return nil
}

func basicAuthEncoded(pat string) string {
	if pat == "" {
		return ""
	}
	return base64.StdEncoding.EncodeToString([]byte(httpBasicAuthUsername + ":" + pat))
}

func (p *Puller) logOp(ctx context.Context, op, repoURL, branch, pat string, elapsed time.Duration, err error) {
	if p == nil || p.logger == nil || !p.logger.Enabled(ctx, slog.LevelDebug) {
		return
	}
	attrs := []slog.Attr{
		slog.String("url", sanitizeLogURL(repoURL, pat)),
		slog.String("branch", branch),
		slog.Int64("duration_ms", elapsed.Milliseconds()),
		slog.Bool("ok", err == nil),
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", sanitizeOutput(err.Error(), pat)))
	}
	p.logger.LogAttrs(ctx, slog.LevelDebug, op, attrs...)
}

func sanitizeLogURL(raw, pat string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, "://") {
		if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" && parsed.Host != "" {
			return sanitizeOutput(parsed.Scheme+"://"+parsed.Host+parsed.Path, pat)
		}
	}
	return sanitizeOutput(trimmed, pat)
}

type sanitizedCommandError struct {
	msg   string
	cause error
}

func (e *sanitizedCommandError) Error() string { return e.msg }

func (e *sanitizedCommandError) Unwrap() []error {
	if e.cause == nil {
		return []error{ErrCommandFailed}
	}
	return []error{ErrCommandFailed, e.cause}
}

func wrapContextError(ctxErr error) error {
	return &sanitizedCommandError{
		msg:   fmt.Sprintf("%s: %s", ErrCommandFailed.Error(), ctxErr.Error()),
		cause: ctxErr,
	}
}

func wrapCommandError(ctx context.Context, op string, err error, pat string) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return wrapContextError(ctxErr)
	}
	detail := sanitizeOutput(err.Error(), pat)
	if detail == "" {
		detail = "unknown error"
	}
	return &sanitizedCommandError{
		msg:   fmt.Sprintf("%s: git %s: %s", ErrCommandFailed.Error(), op, detail),
		cause: err,
	}
}

func sanitizeOutput(output, pat string) string {
	var cleaned string
	if pat != "" {
		cleaned = redact.Secrets(output, pat, basicAuthEncoded(pat))
	} else {
		cleaned = redact.Secrets(output)
	}
	cleaned = strings.TrimSpace(cleaned)
	if len(cleaned) > 1024 {
		cleaned = cleaned[:1024] + "…"
	}
	return cleaned
}

// SanitizeError removes token/auth header values from an arbitrary error string.
func SanitizeError(err error, pat string) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	clean := sanitizeOutput(message, pat)
	if clean == message {
		return err
	}
	return errors.New(clean)
}

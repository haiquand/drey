// Package git implements safe, shallow Git pulls for GitOps sync sources.
//
// All commands are executed with an explicit argument slice (never a shell),
// a per-sync mutex serialises concurrent pulls of the same sync while different
// syncs may run in parallel, and personal access tokens are passed transiently
// through process-level Git configuration environment variables rather than
// being embedded in remote URLs or persisted in .git/config.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/haiquand/drey/internal/execobs"
)

// DefaultGitBinary is the git executable looked up on PATH.
const DefaultGitBinary = "git"

// EnvAllowLocalRepos gates local filesystem repository paths. Local paths are
// denied by default and are only accepted when the environment variable is
// exactly "true"; any other value (including "TRUE" or "1") keeps them denied.
const EnvAllowLocalRepos = "DREY_GITOPS_ALLOW_LOCAL_REPOS"

// hardenedGitConfigArgs are fixed git global options prepended to every git
// invocation: never allow remote helpers, never materialize symlinks, and
// never execute repository hooks.
var hardenedGitConfigArgs = []string{
	"-c", "protocol.ext.allow=never",
	"-c", "core.symlinks=false",
	"-c", "core.hooksPath=/dev/null",
}

// Package errors. Messages never include tokens, auth headers or embedded
// repository credentials.
var (
	// ErrInvalidRequest reports an empty or malformed pull request field.
	ErrInvalidRequest = errors.New("gitops git: invalid request")
	// ErrUnsafeSyncID reports a sync id that could escape the workspace root.
	ErrUnsafeSyncID = errors.New("gitops git: unsafe sync id")
	// ErrUnsafeRepoURL reports a repository URL that is flag-like or embeds
	// credentials.
	ErrUnsafeRepoURL = errors.New("gitops git: unsafe repository url")
	// ErrUnsafeBranch reports an empty or flag-like branch name.
	ErrUnsafeBranch = errors.New("gitops git: unsafe branch")
	// ErrCommandFailed reports a failed git subprocess with sanitized output.
	ErrCommandFailed = errors.New("gitops git: command failed")
	// ErrTokenLeak reports a defensive check that found a PAT persisted in
	// .git/config (it should be impossible because we only use env config).
	ErrTokenLeak = errors.New("gitops git: credential persisted in git config")
)

var authHeaderPattern = regexp.MustCompile(`(?i)(authorization\s*:\s*)([^\r\n]+)`)
var gitConfigValuePattern = regexp.MustCompile(`(?i)(git_config_value_0=)([^\r\n]+)`)

// PullRequest describes one shallow pull of a sync repository.
type PullRequest struct {
	SyncID  string
	RepoURL string
	Branch  string
	// PAT is a transient personal access token. It is never persisted or
	// included in returned errors.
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
	// GitBin overrides the git executable. Empty defaults to "git".
	GitBin string

	logger *slog.Logger
	mu     sync.Mutex
	locks  map[string]*sync.Mutex
}

// PullerOption customises a Puller.
type PullerOption func(*Puller)

// WithLogger injects a logger used for DEBUG-level sanitized exec traces. A
// nil logger disables command tracing.
func WithLogger(logger *slog.Logger) PullerOption {
	return func(p *Puller) {
		if p != nil {
			p.logger = logger
		}
	}
}

// NewPuller creates a Puller rooted at dataDir using the default git binary.
func NewPuller(dataDir string, opts ...PullerOption) *Puller {
	p := &Puller{DataDir: dataDir, GitBin: DefaultGitBinary}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

func (p *Puller) binary() string {
	if p != nil {
		if value := strings.TrimSpace(p.GitBin); value != "" {
			return value
		}
	}
	return DefaultGitBinary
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

// ValidateRepoURL validates a Git repository URL or local path. It rejects
// flag-like values, embedded credentials, git remote-helper syntax, unsupported
// schemes and control characters.
func ValidateRepoURL(raw string) (string, error) {
	return validateRepoURL(raw)
}

func localReposAllowed() bool {
	return os.Getenv(EnvAllowLocalRepos) == "true"
}

func validateLocalRepoPath(path string) (string, error) {
	if !localReposAllowed() {
		return "", fmt.Errorf("%w: local repository paths are disabled; set %s=true to enable them", ErrUnsafeRepoURL, EnvAllowLocalRepos)
	}
	return path, nil
}

func validateRepoURL(raw string) (string, error) {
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
			// Allow the conventional `ssh://git@host/...` username while still
			// rejecting embedded passwords/tokens and option-like usernames.
			if parsed.User != nil {
				username := strings.TrimSpace(parsed.User.Username())
				if _, hasPassword := parsed.User.Password(); hasPassword || username == "" {
					return "", fmt.Errorf("%w: repository url must not embed credentials", ErrUnsafeRepoURL)
				}
				if strings.HasPrefix(username, "-") {
					return "", fmt.Errorf("%w: repository url username must not start with '-'", ErrUnsafeRepoURL)
				}
			}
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
			return validateLocalRepoPath(repoURL)
		default:
			return "", fmt.Errorf("%w: repository url scheme %q is not allowed (use https, ssh, git or a local path)", ErrUnsafeRepoURL, strings.ToLower(parsed.Scheme))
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
		return validateLocalRepoPath(repoURL)
	}
	if strings.Contains(repoURL, ":") {
		return "", fmt.Errorf("%w: repository url must use https, ssh, git or a local filesystem path", ErrUnsafeRepoURL)
	}
	return validateLocalRepoPath(repoURL)
}

// hostStartsWithDash rejects host or username forms that normalize to an
// option-like value starting with '-' (for example ssh://-oProxyCommand=evil,
// ssh://git@-evil, bracket-wrapped hosts, or percent-decoded usernames).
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
// out commit SHA.
func (p *Puller) Sync(ctx context.Context, req PullRequest) (PullResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id, err := ValidateSyncID(req.SyncID)
	if err != nil {
		return PullResult{}, err
	}
	repoURL, err := validateRepoURL(req.RepoURL)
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
	workDir, err := p.WorkspacePath(id)
	if err != nil {
		return PullResult{}, err
	}

	lock := p.lockFor(id)
	lock.Lock()
	defer lock.Unlock()

	parent := filepath.Join(p.DataDir, "gitops")
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return PullResult{}, fmt.Errorf("gitops git: create workspace root: %w", err)
	}

	env := p.buildEnv(req.PAT)
	reclone := true
	if info, statErr := os.Stat(workDir); statErr == nil {
		if !info.IsDir() {
			if err := os.RemoveAll(workDir); err != nil {
				return PullResult{}, fmt.Errorf("gitops git: replace non-directory workspace: %w", err)
			}
		} else if _, gitErr := os.Stat(filepath.Join(workDir, ".git")); gitErr == nil {
			currentURL, cfgErr := p.run(ctx, workDir, env, req.PAT, "config", "--get", "remote.origin.url")
			if cfgErr == nil && currentURL == repoURL {
				reclone = false
			} else if rmErr := os.RemoveAll(workDir); rmErr != nil {
				return PullResult{}, fmt.Errorf("gitops git: reset workspace for remote change: %w", rmErr)
			}
		} else if rmErr := os.RemoveAll(workDir); rmErr != nil {
			return PullResult{}, fmt.Errorf("gitops git: remove partial workspace: %w", rmErr)
		}
	} else if !os.IsNotExist(statErr) {
		return PullResult{}, fmt.Errorf("gitops git: inspect workspace: %w", statErr)
	}

	if reclone {
		if _, err := p.run(ctx, "", env, req.PAT,
			"clone", "--depth=1", "--branch", branch, "--", repoURL, workDir); err != nil {
			_ = os.RemoveAll(workDir)
			return PullResult{}, err
		}
	} else {
		if _, err := p.run(ctx, workDir, env, req.PAT,
			"fetch", "--depth=1", "--force", "--", "origin", branch); err != nil {
			return PullResult{}, err
		}
		if _, err := p.run(ctx, workDir, env, req.PAT, "reset", "--hard", "FETCH_HEAD"); err != nil {
			return PullResult{}, err
		}
		if _, err := p.run(ctx, workDir, env, req.PAT, "clean", "-fd", "--"); err != nil {
			return PullResult{}, err
		}
	}

	commitSHA, err := p.run(ctx, workDir, env, req.PAT, "rev-parse", "HEAD")
	if err != nil {
		return PullResult{}, err
	}
	if commitSHA == "" {
		return PullResult{}, fmt.Errorf("%w: rev-parse HEAD returned an empty commit", ErrCommandFailed)
	}
	if req.PAT != "" {
		configBytes, readErr := os.ReadFile(filepath.Join(workDir, ".git", "config"))
		if readErr != nil {
			return PullResult{}, fmt.Errorf("gitops git: verify git config: %w", readErr)
		}
		configText := string(configBytes)
		if strings.Contains(configText, req.PAT) || strings.Contains(configText, "extraHeader") {
			return PullResult{}, ErrTokenLeak
		}
	}
	return PullResult{WorkDir: workDir, CommitSHA: commitSHA}, nil
}

func (p *Puller) buildEnv(pat string) []string {
	env := make([]string, 0, len(os.Environ())+5)
	for _, entry := range os.Environ() {
		key := entry
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			key = entry[:idx]
		}
		switch key {
		case "GIT_TERMINAL_PROMPT", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0":
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0")
	if pat != "" {
		env = append(env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http.extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Bearer "+pat,
		)
	}
	return env
}

func (p *Puller) run(ctx context.Context, dir string, env []string, pat string, args ...string) (string, error) {
	fullArgs := make([]string, 0, len(hardenedGitConfigArgs)+len(args))
	fullArgs = append(fullArgs, hardenedGitConfigArgs...)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, p.binary(), fullArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	trace := execobs.Begin(ctx, p.logger, p.binary(), fullArgs, dir)
	runErr := cmd.Run()
	trace.Done(cmd, runErr)
	if runErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Errorf("%w: %w", ErrCommandFailed, ctxErr)
		}
		detail := sanitizeOutput(stderr.String(), pat)
		if detail == "" {
			detail = runErr.Error()
		}
		return "", fmt.Errorf("%w: git %s: %s", ErrCommandFailed, gitSubcommand(args), detail)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func gitSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" && i+1 < len(args) {
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			continue
		}
		return args[i]
	}
	return "command"
}

func sanitizeOutput(output, pat string) string {
	if pat != "" {
		output = strings.ReplaceAll(output, pat, "***")
	}
	output = authHeaderPattern.ReplaceAllString(output, `${1}***`)
	output = gitConfigValuePattern.ReplaceAllString(output, `${1}***`)
	output = strings.TrimSpace(output)
	if len(output) > 1024 {
		output = output[:1024] + "…"
	}
	return output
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

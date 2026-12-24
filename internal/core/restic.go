package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/execobs"
)

const (
	maxJSONLineBytes    = 16 << 20
	commandWaitDelay    = 5 * time.Second
	commandDrainTimeout = time.Second
)

var protectedResticEnv = map[string]struct{}{
	"RESTIC_REPOSITORY":       {},
	"RESTIC_REPOSITORY_FILE":  {},
	"RESTIC_PASSWORD":         {},
	"RESTIC_PASSWORD_FILE":    {},
	"RESTIC_PASSWORD_COMMAND": {},
}

// Runner executes restic commands. It never uses a shell: every invocation is
// exec.CommandContext(ctx, bin, args...) with an explicit argument slice.
type Runner struct {
	resticPath string
	prefixArgs []string
	env        []string
	bus        *EventBus
	locker     *RepoLocker
	logger     *slog.Logger
}

// NewRunner creates a restic runner. A nil EventBus or Locker is replaced with
// a fresh instance; the default restic binary name is "restic".
func NewRunner(cfg RunnerConfig) *Runner {
	path := strings.TrimSpace(cfg.ResticPath)
	if path == "" {
		path = "restic"
	}
	bus := cfg.EventBus
	if bus == nil {
		bus = NewEventBus()
	}
	locker := cfg.Locker
	if locker == nil {
		locker = NewRepoLocker()
	}
	return &Runner{
		resticPath: path,
		prefixArgs: append([]string(nil), cfg.PrefixArgs...),
		env:        append([]string(nil), cfg.Env...),
		bus:        bus,
		locker:     locker,
		logger:     cfg.Logger,
	}
}

// EventBus returns the bus used by this runner.
func (r *Runner) EventBus() *EventBus {
	return r.bus
}

// Init initializes a new restic repository.
func (r *Runner) Init(ctx context.Context, repo Repository, opts InitOptions) (*InitResult, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}

	runID, release, err := r.startRun(ctx, repo, OperationInit, opts.RunID, true)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"init", "--json"}
	if opts.RepositoryVersion != "" {
		args = append(args, "--repository-version", opts.RepositoryVersion)
	}

	cmd, trace := r.newCommand(ctx, repo, args)
	stdout, stderr, waitErr := runCaptured(cmd, trace)
	status, code, runErr := classifyCommandOutput(ctx, OperationInit, waitErr, stdout, stderr, secrets...)
	runErr = sanitizeError(runErr, secrets...)

	result := &InitResult{CommandResult: CommandResult{
		RunID:     runID,
		Operation: OperationInit,
		Status:    status,
		ExitCode:  code,
		Output:    sanitizeSecrets(joinOutput(stdout, stderr), secrets...),
		Warnings:  warningsFromStderr(stderr, secrets...),
	}}
	if waitErr == nil {
		var msg struct {
			ID string `json:"id"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(stdout)), &msg) == nil {
			result.RepositoryID = sanitizeSecrets(msg.ID, secrets...)
		}
	}
	r.finishRun(repo, &result.CommandResult, result.RepositoryID, runErr)
	return result, runErr
}

// VerifyExisting verifies that an existing repository can be opened and lists
// its snapshots. It never initializes or modifies the repository.
func (r *Runner) VerifyExisting(ctx context.Context, repo Repository, options ...VerifyOptions) (*VerifyResult, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}
	runID := ""
	if len(options) > 0 {
		runID = options[0].RunID
	}

	sr, err := r.snapshots(ctx, repo, SnapshotsOptions{RunID: runID}, OperationVerifyExisting, false)
	result := &VerifyResult{}
	if sr != nil {
		result.CommandResult = sr.CommandResult
		result.Snapshots = sr.Snapshots
		result.SnapshotCount = len(sr.Snapshots)
	}
	return result, err
}

// Backup runs a streaming restic backup. Progress and summary messages are
// published to the EventBus as they are received. Exit code 3 is treated as a
// completed run with warnings, not as a total failure.
func (r *Runner) Backup(ctx context.Context, repo Repository, opts BackupOptions) (*BackupResult, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}
	if len(opts.Paths) == 0 {
		return nil, fmt.Errorf("backup: at least one path is required")
	}

	runID, release, err := r.startRun(ctx, repo, OperationBackup, opts.RunID, true)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"backup", "--json"}
	if opts.DryRun {
		args = append(args, "--dry-run")
	}
	if opts.Force {
		args = append(args, "--force")
	}
	if opts.Host != "" {
		args = append(args, "--host", opts.Host)
	}
	args = appendFlagValues(args, "--tag", opts.Tags)
	args = appendFlagValues(args, "--exclude", opts.Excludes)
	args = appendFlagValues(args, "--exclude-file", opts.ExcludeFiles)
	args = append(args, "--")
	args = append(args, opts.Paths...)

	cmd, trace := r.newCommand(ctx, repo, args)
	result := &BackupResult{CommandResult: CommandResult{
		RunID:     runID,
		Operation: OperationBackup,
		Status:    StatusFailed,
		ExitCode:  -1,
	}}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		runErr := fmt.Errorf("backup: open stdout: %w", err)
		r.finishRun(repo, &result.CommandResult, "", runErr)
		return result, runErr
	}
	var stderr bytes.Buffer
	var diagnostics strings.Builder
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		trace.Done(cmd, err)
		status, code, runErr := classifyCommand(ctx, OperationBackup, err, "", secrets...)
		result.Status = status
		result.ExitCode = code
		r.finishRun(repo, &result.CommandResult, "", runErr)
		return result, runErr
	}

	var parseErr error
	// Tee every stdout byte into rawStdout so the complete restic --json
	// process output can be persisted without truncation, including lines that
	// fail JSON parsing or are otherwise ignored by the streaming parser.
	var rawStdout bytes.Buffer
	scanner := bufio.NewScanner(io.TeeReader(stdout, &rawStdout))
	scanner.Buffer(make([]byte, 64*1024), maxJSONLineBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg backupMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			if parseErr == nil {
				parseErr = fmt.Errorf("backup: parse restic JSON: %w", err)
			}
			continue
		}
		if msg.MessageType == "" {
			if parseErr == nil {
				parseErr = fmt.Errorf("backup: restic JSON message has no message_type")
			}
			continue
		}

		switch msg.MessageType {
		case "status":
			p := msg.progress()
			for i := range p.CurrentFiles {
				p.CurrentFiles[i] = sanitizeSecrets(p.CurrentFiles[i], secrets...)
			}
			result.Progress = &p
			r.publishEvent(Event{
				RunID:      runID,
				Repository: repo.safeLocation(),
				Operation:  OperationBackup,
				Type:       EventRunProgress,
				Message:    "backup progress",
				Progress:   &p,
			}, secrets...)
		case "summary":
			s := msg.summary()
			result.Summary = &s
			if s.SnapshotID != "" {
				result.SnapshotID = s.SnapshotID
			}
			r.publishEvent(Event{
				RunID:      runID,
				Repository: repo.safeLocation(),
				Operation:  OperationBackup,
				Type:       EventRunSummary,
				Message:    "backup summary",
				Summary:    &s,
				SnapshotID: s.SnapshotID,
			}, secrets...)
		case "error":
			w := msg.warning(secrets...)
			result.Warnings = append(result.Warnings, w)
			diagnostics.WriteString(w.Message)
			diagnostics.WriteByte('\n')
			r.publishEvent(Event{
				RunID:      runID,
				Repository: repo.safeLocation(),
				Operation:  OperationBackup,
				Type:       EventRunWarning,
				Message:    w.Message,
				Warnings:   []Warning{w},
			}, secrets...)
		}
	}
	if err := scanner.Err(); err != nil {
		if parseErr == nil {
			parseErr = fmt.Errorf("backup: read restic output: %w", err)
		}
		stopCommandAndDrain(cmd, stdout)
	}
	waitErr := cmd.Wait()
	trace.Done(cmd, waitErr)

	status, code, runErr := classifyCommandOutput(ctx, OperationBackup, waitErr, diagnostics.String(), stderr.String(), secrets...)
	result.Status = status
	result.ExitCode = code
	rawProcess := rawStdout.String()
	if stderr.Len() > 0 {
		if rawProcess != "" && !strings.HasSuffix(rawProcess, "\n") {
			rawProcess += "\n"
		}
		rawProcess += stderr.String()
	}
	result.Output = sanitizeSecrets(rawProcess, secrets...)
	result.Warnings = append(result.Warnings, warningsFromStderr(stderr.String(), secrets...)...)
	if result.Status == StatusCompletedWithWarnings && len(result.Warnings) == 0 {
		result.Warnings = append(result.Warnings, Warning{
			Message: "restic reported that some source files could not be read",
			Source:  "exit_code_3",
		})
	}
	result.Warnings = sanitizeWarnings(result.Warnings, secrets...)
	if result.Summary != nil {
		result.Summary.SnapshotID = sanitizeSecrets(result.Summary.SnapshotID, secrets...)
	}
	result.SnapshotID = sanitizeSecrets(result.SnapshotID, secrets...)

	if parseErr != nil {
		result.Status = StatusFailed
		runErr = parseErr
	}
	runErr = sanitizeError(runErr, secrets...)
	r.finishRun(repo, &result.CommandResult, result.SnapshotID, runErr)
	return result, runErr
}

// Snapshots lists snapshots in a repository.
func (r *Runner) Snapshots(ctx context.Context, repo Repository, opts SnapshotsOptions) (*SnapshotsResult, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}
	return r.snapshots(ctx, repo, opts, OperationSnapshots, false)
}

func (r *Runner) snapshots(ctx context.Context, repo Repository, opts SnapshotsOptions, op Operation, serialize bool) (*SnapshotsResult, error) {
	runID, release, err := r.startRun(ctx, repo, op, opts.RunID, serialize)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"snapshots", "--json"}
	args = appendFlagValues(args, "--host", opts.Hosts)
	args = appendFlagValues(args, "--tag", opts.Tags)
	args = appendFlagValues(args, "--path", opts.Paths)
	if opts.Latest > 0 {
		args = append(args, "--latest", fmt.Sprintf("%d", opts.Latest))
	}

	cmd, trace := r.newCommand(ctx, repo, args)
	stdout, stderr, waitErr := runCaptured(cmd, trace)
	status, code, runErr := classifyCommandOutput(ctx, op, waitErr, stdout, stderr, secrets...)

	result := &SnapshotsResult{CommandResult: CommandResult{
		RunID:     runID,
		Operation: op,
		Status:    status,
		ExitCode:  code,
		Output:    sanitizeSecrets(strings.TrimSpace(stdout), secrets...),
		Warnings:  warningsFromStderr(stderr, secrets...),
	}}

	if waitErr == nil || status == StatusCompletedWithWarnings {
		var snapshots []Snapshot
		trimmed := strings.TrimSpace(stdout)
		if trimmed == "" {
			result.Status = StatusFailed
			runErr = fmt.Errorf("%s: parse restic snapshots JSON: empty output", op)
		} else if err := json.Unmarshal([]byte(trimmed), &snapshots); err != nil {
			result.Status = StatusFailed
			runErr = fmt.Errorf("%s: parse restic snapshots JSON: %w", op, err)
		} else {
			result.Snapshots = snapshots
		}
	}
	runErr = sanitizeError(runErr, secrets...)
	r.finishRun(repo, &result.CommandResult, "", runErr)
	return result, runErr
}

// KeyPasswd rotates a repository password using `restic key passwd`. The old
// password is supplied through RESTIC_PASSWORD and the new password through the
// child's stdin, never argv, logs or persisted output.
func (r *Runner) KeyPasswd(ctx context.Context, repo Repository, opts KeyPasswdOptions) (*KeyPasswdResult, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}
	if opts.NewPassword == "" {
		return nil, fmt.Errorf("key passwd: new password must not be empty")
	}
	if strings.ContainsAny(opts.NewPassword, "\r\n") {
		return nil, fmt.Errorf("key passwd: new password must not contain line breaks")
	}
	runID, release, err := r.startRun(ctx, repo, OperationKeyPasswd, opts.RunID, true)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	secrets = append(secrets, opts.NewPassword)
	cmd, trace := r.newCommand(ctx, repo, []string{"key", "passwd"})
	cmd.Stdin = strings.NewReader(opts.NewPassword + "\n")
	stdout, stderr, waitErr := runCaptured(cmd, trace)
	status, code, runErr := classifyCommandOutput(ctx, OperationKeyPasswd, waitErr, stdout, stderr, secrets...)
	runErr = sanitizeError(runErr, secrets...)
	result := &KeyPasswdResult{CommandResult: CommandResult{
		RunID:     runID,
		Operation: OperationKeyPasswd,
		Status:    status,
		ExitCode:  code,
		Output:    sanitizeSecrets(joinOutput(stdout, stderr), secrets...),
		Warnings:  sanitizeWarnings(warningsFromStderr(stderr, secrets...), secrets...),
	}}
	r.finishRun(repo, &result.CommandResult, "", runErr)
	return result, runErr
}

// Restore restores a snapshot into a target directory.
func (r *Runner) Restore(ctx context.Context, repo Repository, opts RestoreOptions) (*RestoreResult, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.SnapshotID) == "" {
		return nil, fmt.Errorf("restore: snapshot ID is required")
	}
	if strings.TrimSpace(opts.Target) == "" {
		return nil, fmt.Errorf("restore: target directory is required")
	}

	runID, release, err := r.startRun(ctx, repo, OperationRestore, opts.RunID, true)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"restore", "--json", "--target", opts.Target}
	if opts.Verify {
		args = append(args, "--verify")
	}
	if opts.Delete {
		args = append(args, "--delete")
	}
	if opts.DryRun {
		args = append(args, "--dry-run")
	}
	args = appendFlagValues(args, "--host", opts.Hosts)
	args = appendFlagValues(args, "--tag", opts.Tags)
	args = appendFlagValues(args, "--path", opts.Paths)
	args = appendFlagValues(args, "--include", opts.Includes)
	args = appendFlagValues(args, "--exclude", opts.Excludes)
	args = append(args, "--", opts.SnapshotID)

	cmd, trace := r.newCommand(ctx, repo, args)
	stdout, stderr, waitErr := runCaptured(cmd, trace)
	status, code, runErr := classifyCommandOutput(ctx, OperationRestore, waitErr, stdout, stderr, secrets...)

	result := &RestoreResult{CommandResult: CommandResult{
		RunID:     runID,
		Operation: OperationRestore,
		Status:    status,
		ExitCode:  code,
		Output:    sanitizeSecrets(strings.TrimSpace(stdout), secrets...),
		Warnings:  warningsFromStderr(stderr, secrets...),
	}, SnapshotID: opts.SnapshotID}

	if waitErr == nil || status == StatusCompletedWithWarnings {
		if summary, err := parseRestoreSummary(stdout); err != nil {
			result.Status = StatusFailed
			runErr = fmt.Errorf("restore: parse restic JSON: %w", err)
		} else {
			result.Summary = summary
		}
	}
	runErr = sanitizeError(runErr, secrets...)
	r.finishRun(repo, &result.CommandResult, result.SnapshotID, runErr)
	return result, runErr
}

// Check verifies repository integrity.
func (r *Runner) Check(ctx context.Context, repo Repository, opts CheckOptions) (*CheckResult, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}

	runID, release, err := r.startRun(ctx, repo, OperationCheck, opts.RunID, true)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"check"}
	if opts.ReadData {
		args = append(args, "--read-data")
	}
	if opts.ReadDataSubset != "" {
		args = append(args, "--read-data-subset", opts.ReadDataSubset)
	}

	cmd, trace := r.newCommand(ctx, repo, args)
	stdout, stderr, waitErr := runCaptured(cmd, trace)
	status, code, runErr := classifyCommandOutput(ctx, OperationCheck, waitErr, stdout, stderr, secrets...)

	result := &CheckResult{CommandResult: CommandResult{
		RunID:     runID,
		Operation: OperationCheck,
		Status:    status,
		ExitCode:  code,
		Output:    sanitizeSecrets(joinOutput(stdout, stderr), secrets...),
		Warnings:  warningsFromStderr(stderr, secrets...),
	}}
	runErr = sanitizeError(runErr, secrets...)
	r.finishRun(repo, &result.CommandResult, "", runErr)
	return result, runErr
}

// Forget applies a restic retention policy. It supports both
// Forget(ctx, repo, opts) like Backup/Check and Forget(ctx, ForgetOptions{Repo: repo,...}).
// It never runs restic unlock automatically.
func (r *Runner) Forget(ctx context.Context, target any, options ...ForgetOptions) (*ForgetResult, error) {
	var repo Repository
	var opts ForgetOptions
	switch typed := target.(type) {
	case Repository:
		repo = typed
		if len(options) == 0 {
			return nil, fmt.Errorf("forget: options are required")
		}
		opts = options[0]
	case *Repository:
		if typed == nil {
			return nil, fmt.Errorf("forget: repository is required")
		}
		repo = *typed
		if len(options) == 0 {
			return nil, fmt.Errorf("forget: options are required")
		}
		opts = options[0]
	case ForgetOptions:
		opts = typed
		repo = typed.Repo
	default:
		return nil, fmt.Errorf("forget: expected a Repository or ForgetOptions, got %T", target)
	}
	if err := validateRepository(repo); err != nil {
		return nil, err
	}
	runID, release, err := r.startRun(ctx, repo, OperationForget, opts.RunID, true)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"forget", "--json"}
	appendPositiveFlag := func(flag string, value int) {
		if value > 0 {
			args = append(args, flag, fmt.Sprintf("%d", value))
		}
	}
	appendPositiveFlag("--keep-last", opts.KeepLast)
	appendPositiveFlag("--keep-hourly", opts.KeepHourly)
	appendPositiveFlag("--keep-daily", opts.KeepDaily)
	appendPositiveFlag("--keep-weekly", opts.KeepWeekly)
	appendPositiveFlag("--keep-monthly", opts.KeepMonthly)
	appendPositiveFlag("--keep-yearly", opts.KeepYearly)
	if within := strings.TrimSpace(opts.KeepWithin); within != "" {
		args = append(args, "--keep-within", within)
	}
	args = appendFlagValues(args, "--tag", opts.Tags)
	if host := strings.TrimSpace(opts.Host); host != "" {
		args = append(args, "--host", host)
	}
	if opts.Prune {
		args = append(args, "--prune")
	}
	if opts.DryRun {
		args = append(args, "--dry-run")
	}

	cmd, trace := r.newCommand(ctx, repo, args)
	stdout, stderr, waitErr := runCaptured(cmd, trace)
	status, code, runErr := classifyCommandOutput(ctx, OperationForget, waitErr, stdout, stderr, secrets...)

	result := &ForgetResult{CommandResult: CommandResult{
		RunID: runID, Operation: OperationForget, Status: status, ExitCode: code,
		Output:   sanitizeSecrets(joinOutput(stdout, stderr), secrets...),
		Warnings: warningsFromStderr(stderr, secrets...),
	}}
	runErr = sanitizeError(runErr, secrets...)
	r.finishRun(repo, &result.CommandResult, "", runErr)
	return result, runErr
}

// Unlock removes stale restic locks.
func (r *Runner) Unlock(ctx context.Context, repo Repository, opts UnlockOptions) (*UnlockResult, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}

	runID, release, err := r.startRun(ctx, repo, OperationUnlock, opts.RunID, true)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"unlock"}
	if opts.RemoveAll {
		args = append(args, "--remove-all")
	}

	cmd, trace := r.newCommand(ctx, repo, args)
	stdout, stderr, waitErr := runCaptured(cmd, trace)
	status, code, runErr := classifyCommandOutput(ctx, OperationUnlock, waitErr, stdout, stderr, secrets...)

	result := &UnlockResult{CommandResult: CommandResult{
		RunID:     runID,
		Operation: OperationUnlock,
		Status:    status,
		ExitCode:  code,
		Output:    sanitizeSecrets(joinOutput(stdout, stderr), secrets...),
		Warnings:  warningsFromStderr(stderr, secrets...),
	}}
	runErr = sanitizeError(runErr, secrets...)
	r.finishRun(repo, &result.CommandResult, "", runErr)
	return result, runErr
}

func (r *Runner) startRun(ctx context.Context, repo Repository, op Operation, requestedRunID string, serialize bool) (string, func(), error) {
	runID := requestedRunID
	if runID == "" {
		runID = newRunID()
	}
	release := func() {}
	secrets := r.secretValues(repo)

	if serialize && r.locker != nil {
		rel, err := r.locker.Acquire(ctx, repo.lockKey())
		if err != nil {
			r.publishEvent(Event{
				RunID:      runID,
				Repository: repo.safeLocation(),
				Operation:  op,
				Type:       EventRunFailed,
				Status:     StatusFailed,
				Error:      sanitizeSecrets(fmt.Errorf("%s: %w", op, err).Error(), secrets...),
			}, secrets...)
			return runID, nil, fmt.Errorf("%s: %w", op, err)
		}
		release = rel
	}

	r.publishEvent(Event{
		RunID:      runID,
		Repository: repo.safeLocation(),
		Operation:  op,
		Type:       EventRunStarted,
		Message:    string(op) + " started",
	}, secrets...)
	return runID, release, nil
}

func (r *Runner) finishRun(repo Repository, result *CommandResult, snapshotID string, runErr error) {
	secrets := r.secretValues(repo)
	ev := Event{
		RunID:      result.RunID,
		Repository: repo.safeLocation(),
		Operation:  result.Operation,
		Status:     result.Status,
		ExitCode:   result.ExitCode,
		SnapshotID: snapshotID,
		Warnings:   sanitizeWarnings(result.Warnings, secrets...),
	}
	if runErr != nil {
		ev.Type = EventRunFailed
		ev.Error = sanitizeSecrets(runErr.Error(), secrets...)
	} else {
		ev.Type = EventRunCompleted
		if result.Status == StatusCompletedWithWarnings {
			ev.Message = "completed with warnings"
		} else {
			ev.Message = "completed"
		}
	}
	r.publishEvent(ev, secrets...)
}

func (r *Runner) publishEvent(ev Event, secrets ...string) {
	ev = sanitizeEvent(ev, secrets...)
	if r.bus != nil {
		r.bus.Publish(ev)
	}
}

func (r *Runner) newCommand(ctx context.Context, repo Repository, args []string) (*exec.Cmd, *execobs.Trace) {
	full := make([]string, 0, len(r.prefixArgs)+len(args))
	full = append(full, r.prefixArgs...)
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, r.resticPath, full...)
	configureCommandProcessGroup(cmd)
	cmd.Cancel = func() error { return killCommandProcessGroup(cmd) }
	cmd.WaitDelay = commandWaitDelay
	extras := make([]string, 0, len(r.env)+len(repo.Env))
	extras = append(extras, r.env...)
	extras = append(extras, repo.Env...)
	cmd.Env = buildResticEnv(os.Environ(), extras, repo)
	trace := execobs.Begin(ctx, r.logger, r.resticPath, full, "")
	return cmd, trace
}

func buildResticEnv(base, extras []string, repo Repository) []string {
	extraKeys := make(map[string]struct{}, len(extras))
	filteredExtras := make([]string, 0, len(extras))
	for _, entry := range extras {
		key := envKey(entry)
		if _, protected := protectedResticEnv[key]; protected {
			continue
		}
		extraKeys[key] = struct{}{}
		filteredExtras = append(filteredExtras, entry)
	}

	out := make([]string, 0, len(base)+len(filteredExtras)+2)
	for _, entry := range base {
		key := envKey(entry)
		if _, protected := protectedResticEnv[key]; protected {
			continue
		}
		if _, overridden := extraKeys[key]; overridden {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, filteredExtras...)
	out = append(out,
		"RESTIC_REPOSITORY="+repo.Location,
		"RESTIC_PASSWORD="+repo.Password,
	)
	return out
}

func envKey(entry string) string {
	if i := strings.IndexByte(entry, '='); i >= 0 {
		return entry[:i]
	}
	return entry
}

func runCaptured(cmd *exec.Cmd, trace *execobs.Trace) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	trace.Done(cmd, err)
	return stdout.String(), stderr.String(), err
}

// stopCommandAndDrain kills the command's process group and closes the stdout
// pipe before Wait is called. This prevents a scanner failure (for example
// bufio.ErrTooLong) from leaving Wait blocked on a still-running restic child.
func stopCommandAndDrain(cmd *exec.Cmd, stdout io.ReadCloser) {
	_ = killCommandProcessGroup(cmd)
	if stdout == nil {
		return
	}

	drained := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, stdout)
		close(drained)
	}()
	select {
	case <-drained:
	case <-time.After(commandDrainTimeout):
	}
	// Closing the read side guarantees Wait cannot block even if the process
	// group kill unexpectedly failed or a descendant escaped the group.
	_ = stdout.Close()
}

func classifyCommand(ctx context.Context, op Operation, waitErr error, stderr string, secrets ...string) (Status, int, error) {
	return classifyCommandOutput(ctx, op, waitErr, "", stderr, secrets...)
}

func classifyCommandOutput(ctx context.Context, op Operation, waitErr error, stdout, stderr string, secrets ...string) (Status, int, error) {
	if waitErr == nil {
		return StatusCompleted, 0, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return StatusFailed, exitCode(waitErr), fmt.Errorf("restic %s canceled: %w", op, ctxErr)
	}
	code := exitCode(waitErr)
	sanitizedStderr := sanitizeSecrets(stderr, secrets...)
	combined := sanitizeSecrets(joinOutput(stdout, stderr), secrets...)
	if code == 11 || IsExternalLockOutput(combined) {
		return StatusFailed, code, &ExternalLockError{
			Operation: op,
			ExitCode:  code,
			Stderr:    combined,
		}
	}
	if code == 3 {
		return StatusCompletedWithWarnings, code, nil
	}
	if code >= 0 {
		return StatusFailed, code, &ExitError{
			Operation: op,
			ExitCode:  code,
			Stderr:    sanitizedStderr,
		}
	}
	return StatusFailed, -1, &StartError{
		Operation: op,
		Err:       waitErr,
		Message:   sanitizeSecrets(waitErr.Error(), secrets...),
	}
}

func exitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

// ExitError reports a restic process that exited unsuccessfully. Stderr is
// already sanitized and never contains the repository password.
type ExitError struct {
	Operation Operation
	ExitCode  int
	Stderr    string
}

func (e *ExitError) Error() string {
	msg := fmt.Sprintf("restic %s exited with status %d", e.Operation, e.ExitCode)
	if hint := exitCodeHint(e.ExitCode); hint != "" {
		msg += " (" + hint + ")"
	}
	if stderr := strings.TrimSpace(e.Stderr); stderr != "" {
		msg += ": " + stderr
	}
	return msg
}

// StartError reports a process that could not be started.
type StartError struct {
	Operation Operation
	Err       error
	Message   string
}

func (e *StartError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("restic %s: %s", e.Operation, e.Message)
	}
	return fmt.Sprintf("restic %s: %v", e.Operation, e.Err)
}

func (e *StartError) Unwrap() error { return e.Err }

func exitCodeHint(code int) string {
	switch code {
	case 10:
		return "repository does not exist"
	case 11:
		return "repository is already locked"
	case 12:
		return "incorrect password"
	default:
		return ""
	}
}

func validateRepository(repo Repository) error {
	if strings.TrimSpace(repo.Location) == "" {
		return fmt.Errorf("repository location is required")
	}
	return nil
}

func appendFlagValues(args []string, flag string, values []string) []string {
	for _, value := range values {
		args = append(args, flag, value)
	}
	return args
}

func joinOutput(stdout, stderr string) string {
	stdout = strings.TrimSpace(stdout)
	stderr = strings.TrimSpace(stderr)
	switch {
	case stdout == "":
		return stderr
	case stderr == "":
		return stdout
	default:
		return stdout + "\n" + stderr
	}
}

func sanitize(text, password string) string {
	return sanitizeSecrets(text, password)
}

func sanitizeSecrets(text string, secrets ...string) string {
	if text == "" {
		return text
	}
	// Replace longest secrets first after de-duplication so a shorter secret
	// that is a prefix/substring of a longer one cannot leave fragments of the
	// longer value behind in logs or events.
	unique := make([]string, 0, len(secrets))
	seen := make(map[string]struct{}, len(secrets))
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if _, ok := seen[secret]; ok {
			continue
		}
		seen[secret] = struct{}{}
		unique = append(unique, secret)
	}
	sort.SliceStable(unique, func(i, j int) bool { return len(unique[i]) > len(unique[j]) })
	out := text
	for _, secret := range unique {
		out = strings.ReplaceAll(out, secret, "***")
	}
	return out
}

func sanitizeWarnings(warnings []Warning, secrets ...string) []Warning {
	if len(warnings) == 0 {
		return warnings
	}
	out := make([]Warning, len(warnings))
	for i, w := range warnings {
		w.Message = sanitizeSecrets(w.Message, secrets...)
		w.During = sanitizeSecrets(w.During, secrets...)
		w.Item = sanitizeSecrets(w.Item, secrets...)
		out[i] = w
	}
	return out
}

func warningsFromStderr(stderr string, secrets ...string) []Warning {
	if strings.TrimSpace(stderr) == "" {
		return nil
	}
	var warnings []Warning
	for _, line := range strings.Split(sanitizeSecrets(stderr, secrets...), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		warnings = append(warnings, Warning{Message: line, Source: "stderr"})
	}
	return warnings
}

// collectSecretValues returns every non-empty secret value carried by the
// repository password and sensitive environment entries. It never logs them.
func collectSecretValues(password string, env []string) []string {
	values := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	add := func(value string) {
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		values = append(values, value)
	}
	add(password)
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || value == "" {
			continue
		}
		if isSensitiveEnvKey(strings.TrimSpace(key)) {
			add(value)
		}
	}
	return values
}

func isSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	switch upper {
	case "RESTIC_PASSWORD", "RESTIC_PASSWORD_FILE", "RESTIC_PASSWORD_COMMAND", "RESTIC_REST_PASSWORD":
		return true
	}
	return strings.HasSuffix(upper, "_PASSWORD") ||
		strings.HasSuffix(upper, "_SECRET") ||
		strings.HasSuffix(upper, "_TOKEN")
}

func repositorySecretValues(repo Repository) []string {
	return collectSecretValues(repo.Password, repo.Env)
}

func (r *Runner) secretValues(repo Repository) []string {
	var env []string
	if r != nil {
		env = append(env, r.env...)
	}
	env = append(env, repo.Env...)
	return collectSecretValues(repo.Password, env)
}

type sanitizedError struct {
	msg   string
	cause error
}

func (e *sanitizedError) Error() string { return e.msg }
func (e *sanitizedError) Unwrap() error { return e.cause }

func sanitizeError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	clean := sanitizeSecrets(err.Error(), secrets...)
	if clean == err.Error() {
		return err
	}
	return &sanitizedError{msg: clean, cause: err}
}

func sanitizeEvent(ev Event, secrets ...string) Event {
	ev.Repository = sanitizeSecrets(ev.Repository, secrets...)
	ev.Message = sanitizeSecrets(ev.Message, secrets...)
	ev.SnapshotID = sanitizeSecrets(ev.SnapshotID, secrets...)
	ev.StepID = sanitizeSecrets(ev.StepID, secrets...)
	ev.Actor = sanitizeSecrets(ev.Actor, secrets...)
	ev.Error = sanitizeSecrets(ev.Error, secrets...)
	ev.Warnings = sanitizeWarnings(ev.Warnings, secrets...)
	if ev.Progress != nil {
		progress := *ev.Progress
		progress.CurrentFiles = append([]string(nil), ev.Progress.CurrentFiles...)
		for i := range progress.CurrentFiles {
			progress.CurrentFiles[i] = sanitizeSecrets(progress.CurrentFiles[i], secrets...)
		}
		ev.Progress = &progress
	}
	if ev.Summary != nil {
		summary := *ev.Summary
		summary.SnapshotID = sanitizeSecrets(summary.SnapshotID, secrets...)
		ev.Summary = &summary
	}
	return ev
}

func newRunID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("run-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (r Repository) lockKey() string {
	location := strings.TrimSpace(r.Location)
	if strings.Contains(location, "://") {
		return location
	}
	if abs, err := filepath.Abs(location); err == nil {
		return abs
	}
	return filepath.Clean(location)
}

func (r Repository) safeLocation() string {
	return sanitizeSecrets(r.Location, repositorySecretValues(r)...)
}

type backupMessage struct {
	MessageType string          `json:"message_type"`
	Error       json.RawMessage `json:"error"`
	During      string          `json:"during"`
	Item        string          `json:"item"`

	PercentDone    float64  `json:"percent_done"`
	TotalFiles     int64    `json:"total_files"`
	FilesDone      int64    `json:"files_done"`
	TotalBytes     int64    `json:"total_bytes"`
	BytesDone      int64    `json:"bytes_done"`
	SecondsElapsed float64  `json:"seconds_elapsed"`
	CurrentFiles   []string `json:"current_files"`

	FilesNew            int64     `json:"files_new"`
	FilesChanged        int64     `json:"files_changed"`
	FilesUnmodified     int64     `json:"files_unmodified"`
	DirsNew             int64     `json:"dirs_new"`
	DirsChanged         int64     `json:"dirs_changed"`
	DirsUnmodified      int64     `json:"dirs_unmodified"`
	DataBlobs           int64     `json:"data_blobs"`
	TreeBlobs           int64     `json:"tree_blobs"`
	DataAdded           int64     `json:"data_added"`
	DataAddedPacked     int64     `json:"data_added_packed"`
	TotalFilesProcessed int64     `json:"total_files_processed"`
	TotalBytesProcessed int64     `json:"total_bytes_processed"`
	TotalDuration       float64   `json:"total_duration"`
	BackupStart         time.Time `json:"backup_start"`
	BackupEnd           time.Time `json:"backup_end"`
	SnapshotID          string    `json:"snapshot_id"`
	DryRun              bool      `json:"dry_run"`
}

func (m backupMessage) progress() Progress {
	return Progress{
		PercentDone:    m.PercentDone,
		TotalFiles:     m.TotalFiles,
		FilesDone:      m.FilesDone,
		TotalBytes:     m.TotalBytes,
		BytesDone:      m.BytesDone,
		SecondsElapsed: m.SecondsElapsed,
		CurrentFiles:   append([]string(nil), m.CurrentFiles...),
	}
}

func (m backupMessage) summary() BackupSummary {
	return BackupSummary{
		FilesNew:            m.FilesNew,
		FilesChanged:        m.FilesChanged,
		FilesUnmodified:     m.FilesUnmodified,
		DirsNew:             m.DirsNew,
		DirsChanged:         m.DirsChanged,
		DirsUnmodified:      m.DirsUnmodified,
		DataBlobs:           m.DataBlobs,
		TreeBlobs:           m.TreeBlobs,
		DataAdded:           m.DataAdded,
		DataAddedPacked:     m.DataAddedPacked,
		TotalFilesProcessed: m.TotalFilesProcessed,
		TotalBytesProcessed: m.TotalBytesProcessed,
		TotalDuration:       m.TotalDuration,
		BackupStart:         m.BackupStart,
		BackupEnd:           m.BackupEnd,
		SnapshotID:          m.SnapshotID,
		DryRun:              m.DryRun,
	}
}

func (m backupMessage) warning(secrets ...string) Warning {
	return Warning{
		Message: sanitizeSecrets(m.errorMessage(), secrets...),
		During:  sanitizeSecrets(m.During, secrets...),
		Item:    sanitizeSecrets(m.Item, secrets...),
		Source:  "restic_json",
	}
}

func (m backupMessage) errorMessage() string {
	if len(m.Error) == 0 || string(m.Error) == "null" {
		return "restic reported an error"
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(m.Error, &obj) == nil && obj.Message != "" {
		return obj.Message
	}
	var text string
	if json.Unmarshal(m.Error, &text) == nil && text != "" {
		return text
	}
	return strings.TrimSpace(string(m.Error))
}

func parseRestoreSummary(output string) (*RestoreSummary, error) {
	var summary *RestoreSummary
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 64*1024), maxJSONLineBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg struct {
			MessageType string `json:"message_type"`
			RestoreSummary
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			return nil, err
		}
		if msg.MessageType == "summary" {
			s := RestoreSummary{
				TotalFiles:    msg.TotalFiles,
				FilesRestored: msg.FilesRestored,
				TotalBytes:    msg.TotalBytes,
				BytesRestored: msg.BytesRestored,
			}
			summary = &s
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return summary, nil
}

package core

import (
	"log/slog"
	"time"
)

// Operation identifies a restic operation.
type Operation string

const (
	OperationInit           Operation = "init"
	OperationVerifyExisting Operation = "verify_existing"
	OperationBackup         Operation = "backup"
	OperationSnapshots      Operation = "snapshots"
	OperationRestore        Operation = "restore"
	OperationCheck          Operation = "check"
	OperationForget         Operation = "forget"
	OperationUnlock         Operation = "unlock"
	OperationCopy           Operation = "copy"
	OperationLs             Operation = "ls"
	OperationDump           Operation = "dump"
	OperationKeyPasswd      Operation = "key_passwd"
)

// Status is the terminal state of a restic run.
type Status string

const (
	StatusCompleted             Status = "completed"
	StatusCompletedWithWarnings Status = "completed_with_warnings"
	StatusFailed                Status = "failed"
)

// Warning is non-fatal metadata produced by restic. Warnings are caused by
// incomplete but still usable results, most notably exit code 3.
type Warning struct {
	Message string `json:"message"`
	During  string `json:"during,omitempty"`
	Item    string `json:"item,omitempty"`
	Source  string `json:"source,omitempty"`
}

// Progress is a single restic --json status message.
type Progress struct {
	PercentDone    float64  `json:"percent_done,omitempty"`
	TotalFiles     int64    `json:"total_files,omitempty"`
	FilesDone      int64    `json:"files_done,omitempty"`
	TotalBytes     int64    `json:"total_bytes,omitempty"`
	BytesDone      int64    `json:"bytes_done,omitempty"`
	SecondsElapsed float64  `json:"seconds_elapsed,omitempty"`
	CurrentFiles   []string `json:"current_files,omitempty"`
}

// BackupSummary is the summary emitted at the end of a restic backup.
type BackupSummary struct {
	FilesNew            int64     `json:"files_new,omitempty"`
	FilesChanged        int64     `json:"files_changed,omitempty"`
	FilesUnmodified     int64     `json:"files_unmodified,omitempty"`
	DirsNew             int64     `json:"dirs_new,omitempty"`
	DirsChanged         int64     `json:"dirs_changed,omitempty"`
	DirsUnmodified      int64     `json:"dirs_unmodified,omitempty"`
	DataBlobs           int64     `json:"data_blobs,omitempty"`
	TreeBlobs           int64     `json:"tree_blobs,omitempty"`
	DataAdded           int64     `json:"data_added,omitempty"`
	DataAddedPacked     int64     `json:"data_added_packed,omitempty"`
	TotalFilesProcessed int64     `json:"total_files_processed,omitempty"`
	TotalBytesProcessed int64     `json:"total_bytes_processed,omitempty"`
	TotalDuration       float64   `json:"total_duration,omitempty"`
	BackupStart         time.Time `json:"backup_start,omitempty"`
	BackupEnd           time.Time `json:"backup_end,omitempty"`
	SnapshotID          string    `json:"snapshot_id,omitempty"`
	DryRun              bool      `json:"dry_run,omitempty"`
}

// RestoreSummary is the summary emitted at the end of a restic restore.
type RestoreSummary struct {
	TotalFiles    int64 `json:"total_files,omitempty"`
	FilesRestored int64 `json:"files_restored,omitempty"`
	TotalBytes    int64 `json:"total_bytes,omitempty"`
	BytesRestored int64 `json:"bytes_restored,omitempty"`
}

// Snapshot is a single entry from restic snapshots --json.
type Snapshot struct {
	Time           time.Time      `json:"time"`
	Parent         string         `json:"parent,omitempty"`
	Tree           string         `json:"tree,omitempty"`
	Paths          []string       `json:"paths,omitempty"`
	Hostname       string         `json:"hostname,omitempty"`
	Username       string         `json:"username,omitempty"`
	UID            int            `json:"uid,omitempty"`
	GID            int            `json:"gid,omitempty"`
	Excludes       []string       `json:"excludes,omitempty"`
	Tags           []string       `json:"tags,omitempty"`
	ProgramVersion string         `json:"program_version,omitempty"`
	Summary        *BackupSummary `json:"summary,omitempty"`
	ID             string         `json:"id"`
	ShortID        string         `json:"short_id,omitempty"`
}

// Repository identifies a restic repository. Password is only ever passed to
// restic through RESTIC_PASSWORD and is excluded from JSON serialization.
type Repository struct {
	Location string   `json:"location"`
	Password string   `json:"-"`
	Env      []string `json:"-"`
}

// CommandResult is the common result metadata for every restic operation.
type CommandResult struct {
	RunID     string    `json:"run_id"`
	Operation Operation `json:"operation"`
	Status    Status    `json:"status"`
	ExitCode  int       `json:"exit_code"`
	Output    string    `json:"output,omitempty"`
	Warnings  []Warning `json:"warnings,omitempty"`
}

// InitResult is returned by Runner.Init.
type InitResult struct {
	CommandResult
	RepositoryID string `json:"repository_id,omitempty"`
}

// VerifyResult is returned by Runner.VerifyExisting.
type VerifyResult struct {
	CommandResult
	SnapshotCount int        `json:"snapshot_count"`
	Snapshots     []Snapshot `json:"snapshots,omitempty"`
}

// SnapshotsResult is returned by Runner.Snapshots.
type SnapshotsResult struct {
	CommandResult
	Snapshots []Snapshot `json:"snapshots,omitempty"`
}

// BackupResult is returned by Runner.Backup.
type BackupResult struct {
	CommandResult
	SnapshotID string `json:"snapshot_id,omitempty"`
	// SkippedNoChanges is true when restic backup exited 0 with an empty
	// summary snapshot_id (for example under --skip-if-unchanged). Status
	// remains StatusCompleted.
	SkippedNoChanges bool           `json:"skipped_no_changes,omitempty"`
	Progress         *Progress      `json:"progress,omitempty"`
	Summary          *BackupSummary `json:"summary,omitempty"`
}

// CopySummary summarizes snapshots copied by Runner.Copy.
type CopySummary struct {
	CopiedSnapshots int      `json:"copied_snapshots"`
	SnapshotIDs     []string `json:"snapshot_ids,omitempty"`
}

// CopyResult is returned by Runner.Copy.
type CopyResult struct {
	CommandResult
	Summary *CopySummary `json:"summary,omitempty"`
}

// RestoreResult is returned by Runner.Restore.
type RestoreResult struct {
	CommandResult
	SnapshotID string          `json:"snapshot_id,omitempty"`
	Summary    *RestoreSummary `json:"summary,omitempty"`
}

// CheckResult is returned by Runner.Check.
type CheckResult struct {
	CommandResult
}

// ForgetResult is returned by Runner.Forget.
type ForgetResult struct {
	CommandResult
}

// UnlockResult is returned by Runner.Unlock.
type UnlockResult struct {
	CommandResult
}

// InitOptions controls Runner.Init.
type InitOptions struct {
	RunID                 string
	RepositoryVersion     string
	CopyChunkerParamsFrom *Repository
}

// VerifyOptions controls Runner.VerifyExisting.
type VerifyOptions struct {
	RunID string
}

// BackupOptions controls Runner.Backup.
type BackupOptions struct {
	RunID             string
	Paths             []string
	Tags              []string
	Excludes          []string
	IExcludes         []string
	ExcludeFiles      []string
	ExcludeCaches     bool
	ExcludeIfPresent  []string
	ExcludeLargerThan string
	OneFileSystem     bool
	Host              string
	Compression       string
	SkipIfUnchanged   bool
	LimitUpload       int
	LimitDownload     int
	ReadConcurrency   int
	DryRun            bool
	Force             bool
}

// CopyOptions controls Runner.Copy. Source repository location (including any
// REST Basic Auth userinfo) and password are passed exclusively through
// RESTIC_FROM_REPOSITORY and RESTIC_FROM_PASSWORD; destination credentials
// use RESTIC_PASSWORD and RESTIC_REST_*, never argv.
type CopyOptions struct {
	RunID       string
	From        Repository
	To          Repository
	SnapshotIDs []string
	Hosts       []string
	Tags        []string
	Paths       []string
}

// SnapshotsOptions controls Runner.Snapshots.
type SnapshotsOptions struct {
	RunID  string
	Hosts  []string
	Tags   []string
	Paths  []string
	Latest int
}

// KeyPasswdOptions controls Runner.KeyPasswd. NewPassword is supplied on the
// child's stdin, never through argv, and is sanitized from output/errors.
type KeyPasswdOptions struct {
	RunID       string
	NewPassword string
}

// KeyPasswdResult is returned by Runner.KeyPasswd.
type KeyPasswdResult struct {
	CommandResult
}

// RestoreOptions controls Runner.Restore.
type RestoreOptions struct {
	RunID      string
	SnapshotID string
	Target     string
	Includes   []string
	Excludes   []string
	Hosts      []string
	Tags       []string
	Paths      []string
	Verify     bool
	Delete     bool
	DryRun     bool
}

// CheckOptions controls Runner.Check.
type CheckOptions struct {
	RunID          string
	ReadData       bool
	ReadDataSubset string
}

// ForgetOptions controls Runner.Forget. Zero keep values are omitted.
type ForgetOptions struct {
	// Repo is accepted for callers that use Forget(ctx, ForgetOptions); the
	// method also supports Forget(ctx, repo, opts) like Backup/Check.
	Repo  Repository
	RunID string

	KeepLast    int
	KeepHourly  int
	KeepDaily   int
	KeepWeekly  int
	KeepMonthly int
	KeepYearly  int
	KeepWithin  string

	Tags   []string
	Host   string
	Prune  bool
	DryRun bool
}

// UnlockOptions controls Runner.Unlock.
type UnlockOptions struct {
	RunID     string
	RemoveAll bool
}

// RunnerConfig configures a Runner. ResticPath defaults to "restic".
type RunnerConfig struct {
	ResticPath string
	// PrefixArgs are inserted before restic arguments. They exist for wrappers
	// and test helper binaries; they are passed as an explicit argument slice.
	PrefixArgs []string
	// Env contains additional environment entries. Repository/password entries
	// are always controlled by Repository and cannot be overridden here.
	Env      []string
	EventBus *EventBus
	Locker   *RepoLocker
	// Logger receives DEBUG-level sanitized exec.start/exec.done traces when
	// enabled. Nil disables command tracing.
	Logger *slog.Logger
}

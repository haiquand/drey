package agentproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var resticSizePattern = regexp.MustCompile(`^[0-9]+(?:[kKmMgGtT](?:i?[bB]?)?|[bB])?$`)

// CapBackupOptionsV1 advertises support for v0.1.4 RunDispatchPayload fields
// (iexcludes, exclude_files, exclude_caches, exclude_if_present,
// exclude_larger_than, one_file_system, host, compression, skip_if_unchanged,
// limit_upload, limit_download, read_concurrency). Servers must omit those
// fields when dispatching to agents that do not advertise this capability so
// older agents using strict JSON decoding (DisallowUnknownFields) still accept
// run.dispatch frames.
const CapBackupOptionsV1 = "backup.options.v1"

// HelloPayload is sent by an Agent as the first frame after connecting.
type HelloPayload struct {
	Hostname     string   `json:"hostname"`
	OS           string   `json:"os"`
	Arch         string   `json:"arch"`
	Version      string   `json:"version"`
	Capabilities []string `json:"capabilities"`
}

// Validate rejects missing required hello fields.
func (p HelloPayload) Validate() error {
	if strings.TrimSpace(p.Hostname) == "" {
		return errors.New("agentproto: hello requires hostname")
	}
	if strings.TrimSpace(p.OS) == "" {
		return errors.New("agentproto: hello requires os")
	}
	if strings.TrimSpace(p.Arch) == "" {
		return errors.New("agentproto: hello requires arch")
	}
	if strings.TrimSpace(p.Version) == "" {
		return errors.New("agentproto: hello requires version")
	}
	if len(p.Capabilities) == 0 {
		return errors.New("agentproto: hello requires at least one capability")
	}
	for _, capability := range p.Capabilities {
		if strings.TrimSpace(capability) == "" {
			return errors.New("agentproto: hello capabilities must not contain empty entries")
		}
	}
	return nil
}

// HelloAckPayload acknowledges a hello frame and configures heartbeats.
type HelloAckPayload struct {
	AgentID              string `json:"agent_id"`
	AgentName            string `json:"agent_name"`
	HeartbeatIntervalSec int    `json:"heartbeat_interval_sec"`
	ServerVersion        string `json:"server_version"`
}

// Validate rejects missing required hello_ack fields.
func (p HelloAckPayload) Validate() error {
	if strings.TrimSpace(p.AgentID) == "" {
		return errors.New("agentproto: hello_ack requires agent_id")
	}
	if strings.TrimSpace(p.AgentName) == "" {
		return errors.New("agentproto: hello_ack requires agent_name")
	}
	if p.HeartbeatIntervalSec <= 0 {
		return errors.New("agentproto: hello_ack requires positive heartbeat_interval_sec")
	}
	if strings.TrimSpace(p.ServerVersion) == "" {
		return errors.New("agentproto: hello_ack requires server_version")
	}
	return nil
}

// PingPayload is a keepalive probe. Nonce is optional and echoed by PongPayload.
type PingPayload struct {
	Nonce string `json:"nonce,omitempty"`
}

// Validate accepts any ping payload, including an empty object.
func (PingPayload) Validate() error { return nil }

// PongPayload answers a PingPayload.
type PongPayload struct {
	Nonce string `json:"nonce,omitempty"`
}

// Validate accepts any pong payload, including an empty object.
func (PongPayload) Validate() error { return nil }

// RepoAuth carries short-lived Basic Auth credentials for a Drey-hosted REST
// repository. Its string representation always redacts the token.
type RepoAuth struct {
	Username string `json:"username"`
	Token    string `json:"token"`
}

// Validate rejects empty repository Basic Auth fields.
func (a RepoAuth) Validate() error {
	if strings.TrimSpace(a.Username) == "" {
		return errors.New("agentproto: repo_auth requires username")
	}
	if a.Token == "" {
		return errors.New("agentproto: repo_auth requires token")
	}
	return nil
}

// String redacts the token so credentials cannot leak through logging.
func (a RepoAuth) String() string {
	return fmt.Sprintf("{username:%q token:***}", a.Username)
}

// GoString redacts the token for %#v formatting.
func (a RepoAuth) GoString() string { return a.String() }

// RunDispatchPayload instructs an Agent to execute a run.
type RunDispatchPayload struct {
	RunID             string    `json:"run_id"`
	BackupID          string    `json:"backup_id,omitempty"`
	BackupName        string    `json:"backup_name,omitempty"`
	Operation         string    `json:"operation"`
	RepoURL           string    `json:"repo_url"`
	RepoAuth          *RepoAuth `json:"repo_auth,omitempty"`
	RestUsername      string    `json:"rest_username,omitempty"`
	RestPassword      string    `json:"rest_password,omitempty"`
	ResticPassword    string    `json:"restic_password"`
	Sources           []string  `json:"sources"`
	Excludes          []string  `json:"excludes,omitempty"`
	IExcludes         []string  `json:"iexcludes,omitempty"`
	ExcludeFiles      []string  `json:"exclude_files,omitempty"`
	ExcludeCaches     bool      `json:"exclude_caches,omitempty"`
	ExcludeIfPresent  []string  `json:"exclude_if_present,omitempty"`
	ExcludeLargerThan string    `json:"exclude_larger_than,omitempty"`
	OneFileSystem     bool      `json:"one_file_system,omitempty"`
	Host              string    `json:"host,omitempty"`
	Compression       string    `json:"compression,omitempty"`
	SkipIfUnchanged   bool      `json:"skip_if_unchanged,omitempty"`
	LimitUpload       int       `json:"limit_upload,omitempty"`
	LimitDownload     int       `json:"limit_download,omitempty"`
	ReadConcurrency   int       `json:"read_concurrency,omitempty"`
	Tags              []string  `json:"tags,omitempty"`
}

// Validate rejects missing required dispatch fields without echoing secrets.
func (p RunDispatchPayload) Validate() error {
	if strings.TrimSpace(p.RunID) == "" {
		return errors.New("agentproto: run.dispatch requires run_id")
	}
	if strings.TrimSpace(p.Operation) == "" {
		return errors.New("agentproto: run.dispatch requires operation")
	}
	if strings.TrimSpace(p.RepoURL) == "" {
		return errors.New("agentproto: run.dispatch requires repo_url")
	}
	if p.ResticPassword == "" {
		return errors.New("agentproto: run.dispatch requires restic_password")
	}
	if len(p.Sources) == 0 {
		return errors.New("agentproto: run.dispatch requires at least one source")
	}
	for _, source := range p.Sources {
		if strings.TrimSpace(source) == "" {
			return errors.New("agentproto: run.dispatch sources must not contain empty entries")
		}
	}
	for _, list := range []struct {
		name   string
		values []string
	}{
		{"excludes", p.Excludes},
		{"iexcludes", p.IExcludes},
		{"exclude_files", p.ExcludeFiles},
		{"exclude_if_present", p.ExcludeIfPresent},
		{"tags", p.Tags},
	} {
		for _, entry := range list.values {
			if strings.TrimSpace(entry) == "" {
				return fmt.Errorf("agentproto: run.dispatch %s must not contain empty entries", list.name)
			}
		}
	}
	if comp := strings.TrimSpace(p.Compression); comp != "" && comp != "auto" && comp != "off" && comp != "max" {
		return errors.New("agentproto: run.dispatch compression must be one of auto, off, max")
	}
	if size := strings.TrimSpace(p.ExcludeLargerThan); size != "" && !resticSizePattern.MatchString(size) {
		return errors.New("agentproto: run.dispatch exclude_larger_than must be a valid restic size")
	}
	if strings.ContainsAny(p.Host, "\r\n\x00") {
		return errors.New("agentproto: run.dispatch host must not contain control characters")
	}
	if p.LimitUpload < 0 {
		return errors.New("agentproto: run.dispatch limit_upload must be >= 0")
	}
	if p.LimitDownload < 0 {
		return errors.New("agentproto: run.dispatch limit_download must be >= 0")
	}
	if p.ReadConcurrency < 0 || p.ReadConcurrency > 32 {
		return errors.New("agentproto: run.dispatch read_concurrency must be 0 or between 1 and 32")
	}
	if p.RepoAuth != nil {
		if err := p.RepoAuth.Validate(); err != nil {
			return err
		}
	}
	if (strings.TrimSpace(p.RestUsername) == "") != (p.RestPassword == "") {
		return errors.New("agentproto: run.dispatch external REST auth requires both rest_username and rest_password")
	}
	return nil
}

// String redacts dispatch credentials and the repository password.
func (p RunDispatchPayload) String() string {
	auth := "<none>"
	if p.RepoAuth != nil {
		auth = p.RepoAuth.String()
	}
	return fmt.Sprintf("{run_id:%q operation:%q repo_url:%q repo_auth:%s rest_username:%q rest_password:*** restic_password:*** sources:%v excludes:%v tags:%v}",
		p.RunID, p.Operation, p.RepoURL, auth, p.RestUsername, p.Sources, p.Excludes, p.Tags)
}

// GoString redacts credentials for %#v formatting.
func (p RunDispatchPayload) GoString() string { return p.String() }

// RunCancelPayload asks an Agent to cancel an in-flight run.
type RunCancelPayload struct {
	RunID  string `json:"run_id"`
	Reason string `json:"reason,omitempty"`
}

// Validate rejects missing required cancel fields.
func (p RunCancelPayload) Validate() error {
	if strings.TrimSpace(p.RunID) == "" {
		return errors.New("agentproto: run.cancel requires run_id")
	}
	return nil
}

// Warning mirrors a non-fatal core warning without importing internal/core.
type Warning struct {
	Message string `json:"message"`
	During  string `json:"during,omitempty"`
	Item    string `json:"item,omitempty"`
	Source  string `json:"source,omitempty"`
}

// Progress mirrors a restic backup progress update.
type Progress struct {
	PercentDone    float64  `json:"percent_done,omitempty"`
	TotalFiles     int64    `json:"total_files,omitempty"`
	FilesDone      int64    `json:"files_done,omitempty"`
	TotalBytes     int64    `json:"total_bytes,omitempty"`
	BytesDone      int64    `json:"bytes_done,omitempty"`
	SecondsElapsed float64  `json:"seconds_elapsed,omitempty"`
	CurrentFiles   []string `json:"current_files,omitempty"`
}

// BackupSummary mirrors the summary emitted at the end of a restic backup.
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
	BackupStart         time.Time `json:"backup_start,omitzero"`
	BackupEnd           time.Time `json:"backup_end,omitzero"`
	SnapshotID          string    `json:"snapshot_id,omitempty"`
	DryRun              bool      `json:"dry_run,omitempty"`
}

// RunEventPayload streams a core.Event-shaped run event from Agent to Server.
type RunEventPayload struct {
	RunID      string         `json:"run_id"`
	Type       string         `json:"type"`
	Timestamp  time.Time      `json:"timestamp,omitzero"`
	Repository string         `json:"repository,omitempty"`
	Operation  string         `json:"operation,omitempty"`
	Message    string         `json:"message,omitempty"`
	Level      string         `json:"level,omitempty"`
	Progress   *Progress      `json:"progress,omitempty"`
	Summary    *BackupSummary `json:"summary,omitempty"`
	SnapshotID string         `json:"snapshot_id,omitempty"`
	Status     string         `json:"status,omitempty"`
	ExitCode   int            `json:"exit_code,omitempty"`
	Warnings   []Warning      `json:"warnings,omitempty"`
	Error      string         `json:"error,omitempty"`
	StepID     string         `json:"step_id,omitempty"`
	Actor      string         `json:"actor,omitempty"`
}

// Validate rejects missing required event fields.
func (p RunEventPayload) Validate() error {
	if strings.TrimSpace(p.RunID) == "" {
		return errors.New("agentproto: run.event requires run_id")
	}
	if strings.TrimSpace(p.Type) == "" {
		return errors.New("agentproto: run.event requires type")
	}
	return nil
}

// RunResultPayload reports the terminal outcome of a run. Summary carries the
// optional JSON summary (typically a BackupSummary object) matching the store's
// run summary representation. Output carries the sanitized restic process
// output for persistence in run_logs; older agents may omit it, which decodes
// as an empty string and leaves the log unavailable rather than failing.
type RunResultPayload struct {
	RunID      string          `json:"run_id"`
	Status     string          `json:"status"`
	ExitCode   int             `json:"exit_code"`
	SnapshotID string          `json:"snapshot_id,omitempty"`
	Summary    json.RawMessage `json:"summary,omitempty"`
	Output     string          `json:"output,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// Validate rejects missing required result fields and malformed summaries.
func (p RunResultPayload) Validate() error {
	if strings.TrimSpace(p.RunID) == "" {
		return errors.New("agentproto: run.result requires run_id")
	}
	if strings.TrimSpace(p.Status) == "" {
		return errors.New("agentproto: run.result requires status")
	}
	summary := bytes.TrimSpace(p.Summary)
	if len(summary) > 0 && !json.Valid(summary) {
		return errors.New("agentproto: run.result summary must be valid JSON")
	}
	return nil
}

const maxListDirPathLength = 4096

// DirEntry describes one entry returned by a read-only ListDir call.
type DirEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsDir       bool   `json:"is_dir"`
	HasChildren bool   `json:"has_children,omitempty"`
	Size        *int64 `json:"size,omitempty"`
}

// ListDirRequestPayload asks an Agent for a read-only listing of a single
// absolute directory path.
type ListDirRequestPayload struct {
	ReqID        string `json:"req_id"`
	Path         string `json:"path"`
	IncludeFiles bool   `json:"include_files,omitempty"`
}

// ListDirRequest is a convenience alias for ListDirRequestPayload.
type ListDirRequest = ListDirRequestPayload

// Validate checks req_id and path shape without echoing the path value.
func (p ListDirRequestPayload) Validate() error {
	if strings.TrimSpace(p.ReqID) == "" {
		return errors.New("agentproto: fs.list_dir requires req_id")
	}
	return validateListDirPath(p.Path)
}

// ListDirResponsePayload reports the result of a ListDirRequestPayload.
type ListDirResponsePayload struct {
	ReqID     string     `json:"req_id"`
	Path      string     `json:"path,omitempty"`
	Entries   []DirEntry `json:"entries,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
	ErrorCode string     `json:"error_code,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// ListDirResponse is a convenience alias for ListDirResponsePayload.
type ListDirResponse = ListDirResponsePayload

// Validate checks req_id and entry invariants without echoing paths or error
// details.
func (p ListDirResponsePayload) Validate() error {
	if strings.TrimSpace(p.ReqID) == "" {
		return errors.New("agentproto: fs.list_dir.result requires req_id")
	}
	for _, entry := range p.Entries {
		if strings.TrimSpace(entry.Name) == "" {
			return errors.New("agentproto: fs.list_dir.result entry requires name")
		}
		if strings.TrimSpace(entry.Path) == "" {
			return errors.New("agentproto: fs.list_dir.result entry requires path")
		}
		if entry.Size != nil && *entry.Size < 0 {
			return errors.New("agentproto: fs.list_dir.result entry size must not be negative")
		}
	}
	return nil
}

func validateListDirPath(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("agentproto: fs.list_dir requires path")
	}
	if len(trimmed) > maxListDirPathLength {
		return errors.New("agentproto: fs.list_dir path exceeds maximum length")
	}
	for i := 0; i < len(trimmed); i++ {
		if b := trimmed[i]; b < 0x20 || b == 0x7f {
			return errors.New("agentproto: fs.list_dir path must not contain control characters")
		}
	}
	if !strings.HasPrefix(trimmed, "/") && !isWindowsAbsPath(trimmed) {
		return errors.New("agentproto: fs.list_dir path must be absolute")
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return errors.New("agentproto: fs.list_dir path must not contain parent traversal")
		}
	}
	return nil
}

func isWindowsAbsPath(value string) bool {
	if len(value) < 3 {
		return false
	}
	c := value[0]
	return ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) &&
		value[1] == ':' && (value[2] == '\\' || value[2] == '/')
}

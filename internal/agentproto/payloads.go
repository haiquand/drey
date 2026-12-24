package agentproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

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
	RunID          string    `json:"run_id"`
	BackupID       string    `json:"backup_id,omitempty"`
	BackupName     string    `json:"backup_name,omitempty"`
	Operation      string    `json:"operation"`
	RepoURL        string    `json:"repo_url"`
	RepoAuth       *RepoAuth `json:"repo_auth,omitempty"`
	RestUsername   string    `json:"rest_username,omitempty"`
	RestPassword   string    `json:"rest_password,omitempty"`
	ResticPassword string    `json:"restic_password"`
	Sources        []string  `json:"sources"`
	Excludes       []string  `json:"excludes,omitempty"`
	Tags           []string  `json:"tags,omitempty"`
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
	for _, exclude := range p.Excludes {
		if strings.TrimSpace(exclude) == "" {
			return errors.New("agentproto: run.dispatch excludes must not contain empty entries")
		}
	}
	for _, tag := range p.Tags {
		if strings.TrimSpace(tag) == "" {
			return errors.New("agentproto: run.dispatch tags must not contain empty entries")
		}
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

package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

// RepoType enumerates the supported restic repository backends.
type RepoType string

const (
	// RepoTypeLocal is a repository on a filesystem path.
	RepoTypeLocal RepoType = "local"
	// RepoTypeREST is a repository served by a restic REST server.
	RepoTypeREST RepoType = "rest"
)

func (t RepoType) valid() bool {
	return t == RepoTypeLocal || t == RepoTypeREST
}

// RepoOrigin records how Drey started managing a repository.
type RepoOrigin string

const (
	// RepoOriginInit means Drey ran `restic init` itself.
	RepoOriginInit RepoOrigin = "init"
	// RepoOriginAttach means Drey adopted an existing local restic repository.
	RepoOriginAttach RepoOrigin = "attach"
)

func (o RepoOrigin) valid() bool {
	return o == RepoOriginInit || o == RepoOriginAttach
}

// RunStatus enumerates the lifecycle of a run.
type RunStatus string

const (
	// RunStatusRunning means the operation is in flight.
	RunStatusRunning RunStatus = "running"
	// RunStatusCompleted means the operation finished cleanly.
	RunStatusCompleted RunStatus = "completed"
	// RunStatusCompletedWithWarnings means restic exited with warnings (for
	// example exit code 3: some source files could not be read).
	RunStatusCompletedWithWarnings RunStatus = "completed_with_warnings"
	// RunStatusFailed means the operation failed.
	RunStatusFailed RunStatus = "failed"
	// RunStatusInterrupted marks a run abandoned by a server crash/restart.
	RunStatusInterrupted RunStatus = "interrupted"
	// RunStatusCanceled means the run was canceled by an operator.
	RunStatusCanceled RunStatus = "canceled"
)

func (s RunStatus) valid() bool {
	switch s {
	case RunStatusRunning, RunStatusCompleted, RunStatusCompletedWithWarnings,
		RunStatusFailed, RunStatusInterrupted, RunStatusCanceled:
		return true
	}
	return false
}

// Terminal reports whether no further progress is expected for the status.
func (s RunStatus) Terminal() bool {
	switch s {
	case RunStatusCompleted, RunStatusCompletedWithWarnings, RunStatusFailed,
		RunStatusInterrupted, RunStatusCanceled:
		return true
	}
	return false
}

// Repository passive health status values cached in SQLite.
const (
	RepoHealthNeverChecked = "never_checked"
	RepoHealthHealthy      = "healthy"
	RepoHealthUnreachable  = "unreachable"
)

// Repository is a restic repository managed by Drey. Password is the sealed
// ciphertext; the plaintext is only ever held transiently while sealing.
// RestPassword is the sealed external REST Basic Auth password, if configured.
type Repository struct {
	ID            string
	Name          string
	Type          RepoType
	Location      string
	ManagedBy     string
	Origin        RepoOrigin
	Password      secret.Ciphertext
	RestUsername  string
	RestPassword  secret.Ciphertext
	UsedBytes     int64
	SnapshotCount int
	LastStatus    string
	LastError     string
	LastCheckedAt *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// CreateRepositoryParams describes a new repository. Password is plaintext and
// is sealed with the Store's secret key before it reaches SQLite. RestPassword
// is the optional plaintext password for external REST Basic Auth and is
// sealed under a distinct purpose and the repository id as AAD.
type CreateRepositoryParams struct {
	Name         string
	Type         RepoType
	Location     string
	ManagedBy    string
	Origin       RepoOrigin
	Password     []byte
	RestUsername string
	RestPassword []byte
}

// UpdateRepositoryParams applies the non-nil fields. Password and RestPassword,
// when non-empty, are plaintext and are re-sealed. ClearRestPassword removes
// the stored external REST sealed password.
type UpdateRepositoryParams struct {
	Name              *string
	Location          *string
	ManagedBy         *string
	Password          []byte
	RestUsername      *string
	RestPassword      []byte
	ClearRestPassword bool
}

// UpdateRepositoryStatusParams updates the passive repository health cache.
// Nil fields leave the corresponding column unchanged.
type UpdateRepositoryStatusParams struct {
	UsedBytes     *int64
	SnapshotCount *int
	LastStatus    *string
	LastError     *string
	LastCheckedAt *time.Time
}

// RepoToken authenticates an Agent against a single repository. TokenHash is
// the SHA-256 of the plaintext token and is never serialised to clients;
// TokenPrefix/TokenFingerprint are the masked display values.
type RepoToken struct {
	ID               string
	RepoID           string
	Name             string
	TokenPrefix      string
	TokenFingerprint string
	TokenHash        string `json:"-"`
	AppendOnly       bool
	LastUsedAt       *time.Time
	CreatedAt        time.Time
	RevokedAt        *time.Time
}

// Revoked reports whether the token has been revoked.
func (t RepoToken) Revoked() bool { return t.RevokedAt != nil }

// Masked returns the display form of the token, safe for lists and logs.
// Repo tokens use the drey_rp_ scheme and render as drey_rp_••••xxxx where xxxx
// are the last four characters of the stored prefix's random part.
func (t RepoToken) Masked() string {
	if t.TokenPrefix == "" {
		return "…"
	}
	if strings.HasPrefix(t.TokenPrefix, RepoTokenScheme) {
		randomPart := strings.TrimPrefix(t.TokenPrefix, RepoTokenScheme)
		if len(randomPart) >= 4 {
			return RepoTokenScheme + "••••" + randomPart[len(randomPart)-4:]
		}
	}
	return t.TokenPrefix + "…"
}

// Agent is a registered remote execution node. TokenHash is the SHA-256 of the
// plaintext drey_ag_ token and is never serialised; TokenPrefix and
// TokenFingerprint are display-only metadata. GrantedRepoCount is the number of
// repository grants bound to the agent.
type Agent struct {
	ID               string
	Name             string
	TokenPrefix      string
	TokenFingerprint string
	TokenHash        string `json:"-"`
	Hostname         string
	OS               string
	Arch             string
	Version          string
	LastSeenAt       *time.Time
	RevokedAt        *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	GrantedRepoCount int
}

// Revoked reports whether the agent token has been revoked.
func (a Agent) Revoked() bool { return a.RevokedAt != nil }

// Masked returns the display form of the agent token, safe for lists and logs.
func (a Agent) Masked() string {
	if a.TokenPrefix == "" {
		return "…"
	}
	return a.TokenPrefix + "…"
}

// CreateAgentParams describes a new agent registration. Name is required;
// metadata fields default to empty strings.
type CreateAgentParams struct {
	Name     string
	Hostname string
	OS       string
	Arch     string
	Version  string
}

// GrantPermission enumerates the repository permissions an agent may hold.
// Agent repository access is locked to append_only; GrantPermissionFull is
// retained only so legacy values can be recognized and rejected.
type GrantPermission string

const (
	// GrantPermissionAppendOnly allows writing snapshots but no deletion.
	GrantPermissionAppendOnly GrantPermission = "append_only"
	// GrantPermissionFull is the retired permission value; it is no longer
	// accepted for writes and migration v14 normalizes legacy rows.
	GrantPermissionFull GrantPermission = "full"
)

func (p GrantPermission) valid() bool {
	return p == GrantPermissionAppendOnly
}

// AgentRepoGrant authorizes one agent to use one repository with a permission.
type AgentRepoGrant struct {
	ID         string
	AgentID    string
	RepoID     string
	Permission GrantPermission
	CreatedAt  time.Time
}

// UpsertGrantParams describes a grant to create or update. Permission defaults
// to append_only when empty.
type UpsertGrantParams struct {
	AgentID    string
	RepoID     string
	Permission GrantPermission
}

// Source describes a reusable set of backup source paths and excludes. It is
// bound to backups via backups.source_id and survives independent of them.
// AgentID identifies the remote execution host (empty means Local Server).
type Source struct {
	ID        string
	Name      string
	Paths     []string
	Excludes  []string
	AgentID   string
	ManagedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateSourceParams describes a new source.
type CreateSourceParams struct {
	Name      string
	Paths     []string
	Excludes  []string
	AgentID   string
	ManagedBy string
}

// UpdateSourceParams applies the non-nil fields.
type UpdateSourceParams struct {
	Name      *string
	Paths     *[]string
	Excludes  *[]string
	AgentID   *string
	ManagedBy *string
}

// Backup describes what to back up and how long to keep it. Sources, Excludes and
// Tags are string lists; Retention is a JSON object (restic retention policy).
// Schedule is the optional embedded cron trigger stored in schedule_json.
type Backup struct {
	ID                string
	Name              string
	RepoID            string
	SourceID          string
	AgentID           string
	ManagedBy         string
	Sources           []string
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
	Tags              []string
	Retention         map[string]any
	Schedule          Schedule
	// Latest run summary cache columns updated atomically by FinishRun.
	LastRunID        string
	LastRunStatus    string
	LastSnapshotID   string
	LastSnapshotSize int64
	LastRunAt        *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// CreateBackupParams describes a new backup.
type CreateBackupParams struct {
	Name              string
	RepoID            string
	SourceID          string
	AgentID           string
	ManagedBy         string
	Sources           []string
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
	Tags              []string
	Retention         map[string]any
	Schedule          *Schedule
}

// UpdateBackupParams applies the non-nil fields. A non-nil Schedule replaces the
// embedded trigger; pass an empty Schedule to clear it. A non-nil SourceID
// binds (or clears, when empty) the backup's source reference.
type UpdateBackupParams struct {
	Name              *string
	RepoID            *string
	SourceID          *string
	AgentID           *string
	ManagedBy         *string
	Sources           *[]string
	Excludes          *[]string
	IExcludes         *[]string
	ExcludeFiles      *[]string
	ExcludeCaches     *bool
	ExcludeIfPresent  *[]string
	ExcludeLargerThan *string
	OneFileSystem     *bool
	Host              *string
	Compression       *string
	SkipIfUnchanged   *bool
	LimitUpload       *int
	LimitDownload     *int
	ReadConcurrency   *int
	Tags              *[]string
	Retention         *map[string]any
	Schedule          *Schedule
}

// Run records one operation against a repository. BackupID is nil for ad-hoc runs.
// SourceName snapshots the backup's source name at run creation time.
type Run struct {
	ID         string
	BackupID   *string
	RepoID     string
	AgentID    string
	SourceName string
	Operation  string
	Status     RunStatus
	ExitCode   *int
	SnapshotID string
	Summary    json.RawMessage
	ErrorMsg   string
	StartedAt  time.Time
	FinishedAt *time.Time
}

// CreateRunParams starts a run. Status defaults to running when empty.
type CreateRunParams struct {
	BackupID   *string
	RepoID     string
	AgentID    string
	SourceName string
	Operation  string
	Status     RunStatus
	StartedAt  time.Time
}

// FinishRunParams closes a run.
type FinishRunParams struct {
	Status     RunStatus
	ExitCode   *int
	SnapshotID string
	Summary    json.RawMessage
	ErrorMsg   string
}

const (
	// idSize is the number of random bytes behind every primary key.
	idSize = 16

	// tokenScheme prefixes generated Agent tokens.
	tokenScheme = "drey_"
	// RepoTokenScheme prefixes generated repository Agent tokens.
	RepoTokenScheme = "drey_rp_"
	// tokenRandomBytes is the entropy of an Agent token (256 bits).
	tokenRandomBytes = 32
	// tokenPrefixLen is how much of the token is kept for display/lookup-ish
	// identification. It is a non-secret substring.
	tokenPrefixLen = 12
	// tokenFingerprintLen is the length of the short SHA-256 display fingerprint.
	tokenFingerprintLen = 16
)

func newID() (string, error) {
	buf := make([]byte, idSize)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("store: generate id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func validateName(kind, name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fmt.Errorf("%w: %s name must not be empty", ErrInvalid, kind)
	}
	return trimmed, nil
}

func validateText(kind, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%w: %s must not be empty", ErrInvalid, kind)
	}
	return trimmed, nil
}

func marshalStringList(kind string, values []string) (string, error) {
	if values == nil {
		values = []string{}
	}
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			return "", fmt.Errorf("%w: %s contains an empty entry", ErrInvalid, kind)
		}
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("%w: %s is not encodable: %v", ErrInvalid, kind, err)
	}
	return string(encoded), nil
}

func parseStringList(kind, raw string) ([]string, error) {
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, fmt.Errorf("store: stored %s is not a JSON string list: %w", kind, err)
	}
	if values == nil {
		values = []string{}
	}
	return values, nil
}

func marshalObject(kind string, value map[string]any) (string, error) {
	if value == nil {
		value = map[string]any{}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("%w: %s is not encodable: %v", ErrInvalid, kind, err)
	}
	return string(encoded), nil
}

func parseObject(kind, raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}, nil
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, fmt.Errorf("store: stored %s is not a JSON object: %w", kind, err)
	}
	if value == nil {
		value = map[string]any{}
	}
	return value, nil
}

// normalizeSummary ensures a JSON document is stored and parsed consistently.
func normalizeSummary(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "{}", nil
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("%w: summary must be a JSON object: %v", ErrInvalid, err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("%w: summary is not encodable: %v", ErrInvalid, err)
	}
	return string(encoded), nil
}

func parseSummary(raw string) (json.RawMessage, error) {
	if strings.TrimSpace(raw) == "" {
		return json.RawMessage("{}"), nil
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, fmt.Errorf("store: stored summary is not a JSON object: %w", err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("store: stored summary is not encodable: %w", err)
	}
	return json.RawMessage(encoded), nil
}

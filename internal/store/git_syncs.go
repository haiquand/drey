package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

// GitSyncAuthType enumerates the supported Git authentication modes.
type GitSyncAuthType string

const (
	// GitSyncAuthNone is used for public or local repositories.
	GitSyncAuthNone GitSyncAuthType = "none"
	// GitSyncAuthToken uses a sealed HTTPS personal access token.
	GitSyncAuthToken GitSyncAuthType = "token"
)

func (t GitSyncAuthType) valid() bool {
	return t == GitSyncAuthNone || t == GitSyncAuthToken
}

// Git sync status values persisted in git_syncs.last_status.
const (
	GitSyncStatusIdle            = "idle"
	GitSyncStatusPendingApproval = "pending_approval"
	GitSyncStatusSucceeded       = "succeeded"
	GitSyncStatusFailed          = "failed"
	GitSyncStatusNoop            = "noop"
)

const (
	gitSyncColumns              = `id, name, repo_url, branch, scan_paths_json, auth_type, auth_secret_sealed, webhook_secret_sealed, poll_interval_sec, auto_apply, auto_apply_deletes, enabled, last_commit_sha, last_status, last_error, last_plan_json, last_synced_at, provider_id, webhook_enabled, remote_head_sha, sops_enabled, created_at, updated_at`
	gitSyncAuthSecretPurpose    = "git-sync-auth-secret"
	gitSyncWebhookSecretPurpose = "git-sync-webhook-secret"
	defaultGitSyncBranch        = "main"
)

// GitSync describes one GitOps synchronization source. Sealed secrets are
// deliberately absent from the read model; the Has* booleans expose only their
// presence and internal callers use DecryptGitSync*Secret when needed.
type GitSync struct {
	ID               string
	Name             string
	RepoURL          string
	Branch           string
	ScanPaths        []string
	AuthType         GitSyncAuthType
	HasAuthSecret    bool
	HasWebhookSecret bool
	WebhookEnabled   bool
	ProviderID       string
	RemoteHeadSHA    string
	SopsEnabled      bool
	PollIntervalSec  int
	AutoApply        bool
	AutoApplyDeletes bool
	Enabled          bool
	LastCommitSHA    string
	LastStatus       string
	LastError        string
	LastPlan         json.RawMessage
	LastSyncedAt     *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// CreateGitSyncParams describes a new GitOps synchronization source. Enabled
// defaults to true when omitted. AuthSecret and WebhookSecret are plaintext
// inputs sealed with the Store's secret key before reaching SQLite.
type CreateGitSyncParams struct {
	Name             string
	RepoURL          string
	Branch           string
	ScanPaths        []string
	AuthType         GitSyncAuthType
	AuthSecret       []byte
	WebhookSecret    []byte
	WebhookEnabled   *bool
	ProviderID       string
	RemoteHeadSHA    string
	SopsEnabled      bool
	PollIntervalSec  int
	AutoApply        bool
	AutoApplyDeletes bool
	Enabled          *bool
}

// UpdateGitSyncParams applies the non-nil fields. A non-nil AuthSecret or
// WebhookSecret replaces the sealed value; an empty non-nil slice removes it.
type UpdateGitSyncParams struct {
	Name             *string
	RepoURL          *string
	Branch           *string
	ScanPaths        *[]string
	AuthType         *GitSyncAuthType
	AuthSecret       []byte
	WebhookSecret    []byte
	WebhookEnabled   *bool
	ProviderID       *string
	RemoteHeadSHA    *string
	SopsEnabled      *bool
	PollIntervalSec  *int
	AutoApply        *bool
	AutoApplyDeletes *bool
	Enabled          *bool
	LastCommitSHA    *string
	LastStatus       *string
	LastError        *string
	LastPlan         *json.RawMessage
	LastSyncedAt     *time.Time
}

// CreateGitSync inserts a GitOps sync configuration.
func (s *Store) CreateGitSync(ctx context.Context, params CreateGitSyncParams) (*GitSync, error) {
	name, err := validateName("git sync", params.Name)
	if err != nil {
		return nil, err
	}
	repoURL, err := validateText("git sync repo_url", params.RepoURL)
	if err != nil {
		return nil, err
	}
	branch := strings.TrimSpace(params.Branch)
	if branch == "" {
		branch = defaultGitSyncBranch
	}
	scanPaths, err := normalizeStringList("git sync scan_paths", params.ScanPaths)
	if err != nil {
		return nil, err
	}
	if len(scanPaths) == 0 {
		scanPaths = []string{"."}
	}
	authType := params.AuthType
	if authType == "" {
		authType = GitSyncAuthNone
	}
	if !authType.valid() {
		return nil, fmt.Errorf("%w: git sync auth_type %q must be %q or %q",
			ErrInvalid, string(authType), GitSyncAuthNone, GitSyncAuthToken)
	}
	if err := validateGitSyncPollInterval(params.PollIntervalSec); err != nil {
		return nil, err
	}
	scanPathsJSON, err := marshalStringList("git sync scan_paths", scanPaths)
	if err != nil {
		return nil, err
	}
	providerID := strings.TrimSpace(params.ProviderID)
	if providerID != "" {
		if _, err := s.GetGitProviderByID(ctx, providerID); err != nil {
			return nil, fmt.Errorf("store: create git sync provider %q: %w", providerID, err)
		}
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	authCiphertext, err := s.sealOptionalGitSyncSecret(id, params.AuthSecret, gitSyncAuthSecretPurpose, "auth secret")
	if err != nil {
		return nil, err
	}
	webhookCiphertext, err := s.sealOptionalGitSyncSecret(id, params.WebhookSecret, gitSyncWebhookSecretPurpose, "webhook secret")
	if err != nil {
		return nil, err
	}
	enabled := true
	if params.Enabled != nil {
		enabled = *params.Enabled
	}
	webhookEnabled := true
	if params.WebhookEnabled != nil {
		webhookEnabled = *params.WebhookEnabled
	}
	now := formatTextTimestamp(s.now())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO git_syncs (`+gitSyncColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, '', '', NULL, ?, ?, '', ?, ?, ?)`,
		id, name, repoURL, branch, scanPathsJSON, string(authType),
		nullableCiphertext(authCiphertext), nullableCiphertext(webhookCiphertext),
		params.PollIntervalSec, boolInt(params.AutoApply), boolInt(params.AutoApplyDeletes),
		boolInt(enabled), GitSyncStatusIdle, nullableStringID(providerID),
		boolInt(webhookEnabled), boolInt(params.SopsEnabled), now, now,
	); err != nil {
		return nil, fmt.Errorf("store: create git sync %q: %w", name, classifyError(err))
	}
	return s.GetGitSyncByID(ctx, id)
}

// GetGitSyncByID loads a GitOps sync configuration by id.
func (s *Store) GetGitSyncByID(ctx context.Context, id string) (*GitSync, error) {
	id = strings.TrimSpace(id)
	row := s.db.QueryRowContext(ctx, `SELECT `+gitSyncColumns+` FROM git_syncs WHERE id = ?`, id)
	sync, _, _, err := scanGitSync(row, id)
	return sync, err
}

// GetGitSyncByName loads a GitOps sync configuration by its unique name.
func (s *Store) GetGitSyncByName(ctx context.Context, name string) (*GitSync, error) {
	trimmed := strings.TrimSpace(name)
	row := s.db.QueryRowContext(ctx, `SELECT `+gitSyncColumns+` FROM git_syncs WHERE name = ?`, trimmed)
	sync, _, _, err := scanGitSync(row, trimmed)
	return sync, err
}

// ListGitSyncs returns every GitOps sync configuration ordered by name.
func (s *Store) ListGitSyncs(ctx context.Context) ([]GitSync, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+gitSyncColumns+` FROM git_syncs ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list git syncs: %w", classifyError(err))
	}
	defer rows.Close()

	syncs := make([]GitSync, 0, 8)
	for rows.Next() {
		sync, _, _, err := scanGitSync(rows, "")
		if err != nil {
			return nil, err
		}
		syncs = append(syncs, *sync)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list git syncs: %w", err)
	}
	return syncs, nil
}

// UpdateGitSync applies the non-nil fields and returns the stored row.
func (s *Store) UpdateGitSync(ctx context.Context, id string, params UpdateGitSyncParams) (*GitSync, error) {
	id = strings.TrimSpace(id)
	var updated *GitSync
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		sync, authCiphertext, webhookCiphertext, err := scanGitSync(tx.QueryRowContext(ctx,
			`SELECT `+gitSyncColumns+` FROM git_syncs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if sync.Name, err = validateName("git sync", *params.Name); err != nil {
				return err
			}
		}
		if params.RepoURL != nil {
			if sync.RepoURL, err = validateText("git sync repo_url", *params.RepoURL); err != nil {
				return err
			}
		}
		if params.Branch != nil {
			branch := strings.TrimSpace(*params.Branch)
			if branch == "" {
				return fmt.Errorf("%w: git sync branch must not be empty", ErrInvalid)
			}
			sync.Branch = branch
		}
		if params.ScanPaths != nil {
			paths, err := normalizeStringList("git sync scan_paths", *params.ScanPaths)
			if err != nil {
				return err
			}
			if len(paths) == 0 {
				paths = []string{"."}
			}
			sync.ScanPaths = paths
		}
		if params.AuthType != nil {
			authType := *params.AuthType
			if authType == "" {
				authType = GitSyncAuthNone
			}
			if !authType.valid() {
				return fmt.Errorf("%w: git sync auth_type %q must be %q or %q",
					ErrInvalid, string(authType), GitSyncAuthNone, GitSyncAuthToken)
			}
			sync.AuthType = authType
		}
		if params.PollIntervalSec != nil {
			if err := validateGitSyncPollInterval(*params.PollIntervalSec); err != nil {
				return err
			}
			sync.PollIntervalSec = *params.PollIntervalSec
		}
		if params.AutoApply != nil {
			sync.AutoApply = *params.AutoApply
		}
		if params.AutoApplyDeletes != nil {
			sync.AutoApplyDeletes = *params.AutoApplyDeletes
		}
		if params.Enabled != nil {
			sync.Enabled = *params.Enabled
		}
		if params.WebhookEnabled != nil {
			sync.WebhookEnabled = *params.WebhookEnabled
		}
		if params.SopsEnabled != nil {
			sync.SopsEnabled = *params.SopsEnabled
		}
		if params.RemoteHeadSHA != nil {
			sync.RemoteHeadSHA = strings.TrimSpace(*params.RemoteHeadSHA)
		}
		if params.ProviderID != nil {
			providerID := strings.TrimSpace(*params.ProviderID)
			if providerID != "" {
				if _, err := s.GetGitProviderByID(ctx, providerID); err != nil {
					return fmt.Errorf("store: update git sync provider %q: %w", providerID, err)
				}
			}
			sync.ProviderID = providerID
		}
		if params.LastCommitSHA != nil {
			sync.LastCommitSHA = strings.TrimSpace(*params.LastCommitSHA)
		}
		if params.LastStatus != nil {
			status := strings.TrimSpace(*params.LastStatus)
			if status == "" {
				status = GitSyncStatusIdle
			}
			sync.LastStatus = status
		}
		if params.LastError != nil {
			sync.LastError = strings.TrimSpace(*params.LastError)
		}
		if params.LastPlan != nil {
			normalized, err := normalizeLastPlan(*params.LastPlan)
			if err != nil {
				return err
			}
			sync.LastPlan = normalized
		}
		if params.LastSyncedAt != nil {
			synced := params.LastSyncedAt.UTC()
			sync.LastSyncedAt = &synced
		}
		if params.AuthSecret != nil {
			switch {
			case len(params.AuthSecret) == 0:
				authCiphertext = nil
			case s.key == nil:
				return fmt.Errorf("store: update git sync: %w", ErrNoSecretKey)
			default:
				sealed, err := s.key.EncryptWithContext(params.AuthSecret, gitSyncAuthSecretPurpose, id)
				if err != nil {
					return fmt.Errorf("store: seal git sync auth secret: %w", err)
				}
				authCiphertext = sealed
			}
		}
		if params.WebhookSecret != nil {
			switch {
			case len(params.WebhookSecret) == 0:
				webhookCiphertext = nil
			case s.key == nil:
				return fmt.Errorf("store: update git sync: %w", ErrNoSecretKey)
			default:
				sealed, err := s.key.EncryptWithContext(params.WebhookSecret, gitSyncWebhookSecretPurpose, id)
				if err != nil {
					return fmt.Errorf("store: seal git sync webhook secret: %w", err)
				}
				webhookCiphertext = sealed
			}
		}
		scanPathsJSON, err := marshalStringList("git sync scan_paths", sync.ScanPaths)
		if err != nil {
			return err
		}
		lastPlanJSON := string(sync.LastPlan)
		var lastSyncedAt any
		if sync.LastSyncedAt != nil {
			lastSyncedAt = formatTextTimestamp(*sync.LastSyncedAt)
		}
		sync.UpdatedAt = s.now().UTC()
		if _, err := tx.ExecContext(ctx, `UPDATE git_syncs SET
			name = ?, repo_url = ?, branch = ?, scan_paths_json = ?, auth_type = ?,
			auth_secret_sealed = ?, webhook_secret_sealed = ?, poll_interval_sec = ?,
			auto_apply = ?, auto_apply_deletes = ?, enabled = ?, last_commit_sha = ?,
			last_status = ?, last_error = ?, last_plan_json = ?, last_synced_at = ?, provider_id = ?,
			webhook_enabled = ?, remote_head_sha = ?, sops_enabled = ?, updated_at = ?
			WHERE id = ?`,
			sync.Name, sync.RepoURL, sync.Branch, scanPathsJSON, string(sync.AuthType),
			nullableCiphertext(authCiphertext), nullableCiphertext(webhookCiphertext),
			sync.PollIntervalSec, boolInt(sync.AutoApply), boolInt(sync.AutoApplyDeletes),
			boolInt(sync.Enabled), sync.LastCommitSHA, sync.LastStatus, sync.LastError,
			lastPlanJSON, lastSyncedAt, nullableStringID(sync.ProviderID),
			boolInt(sync.WebhookEnabled), sync.RemoteHeadSHA, boolInt(sync.SopsEnabled),
			formatTextTimestamp(sync.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update git sync %q: %w", id, classifyError(err))
		}
		stored, _, _, err := scanGitSync(tx.QueryRowContext(ctx,
			`SELECT `+gitSyncColumns+` FROM git_syncs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		updated = stored
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// DeleteGitSync removes a GitOps sync configuration and its owned database
// rows via the protected transactional cascade. External references return
// ErrConflict and delete nothing.
func (s *Store) DeleteGitSync(ctx context.Context, id string) error {
	return s.DeleteGitSyncCascade(ctx, id)
}

// CountPendingGitSyncs returns how many syncs currently have a plan awaiting
// manual approval.
func (s *Store) CountPendingGitSyncs(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM git_syncs WHERE last_status = ?`, GitSyncStatusPendingApproval).Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count pending git syncs: %w", classifyError(err))
	}
	return count, nil
}

// DecryptGitSyncAuthSecret opens the sealed Git PAT for internal callers.
func (s *Store) DecryptGitSyncAuthSecret(ctx context.Context, id string) ([]byte, error) {
	return s.decryptGitSyncSecret(ctx, id, "auth_secret_sealed", gitSyncAuthSecretPurpose, "auth secret")
}

// DecryptGitSyncWebhookSecret opens the sealed webhook secret for internal
// callers. Plaintext is never stored in the GitSync read model or returned by
// list endpoints.
func (s *Store) DecryptGitSyncWebhookSecret(ctx context.Context, id string) ([]byte, error) {
	return s.decryptGitSyncSecret(ctx, id, "webhook_secret_sealed", gitSyncWebhookSecretPurpose, "webhook secret")
}

func (s *Store) decryptGitSyncSecret(ctx context.Context, id, column, purpose, label string) ([]byte, error) {
	id = strings.TrimSpace(id)
	if s.key == nil {
		return nil, fmt.Errorf("store: decrypt git sync %s: %w", label, ErrNoSecretKey)
	}
	var ciphertext []byte
	query := `SELECT ` + column + ` FROM git_syncs WHERE id = ?`
	err := s.db.QueryRowContext(ctx, query, id).Scan(&ciphertext)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("store: git sync %q: %w", id, ErrNotFound)
	case err != nil:
		return nil, fmt.Errorf("store: load git sync %q %s: %w", id, label, err)
	case len(ciphertext) == 0:
		return nil, fmt.Errorf("%w: git sync %q has no stored %s", ErrInvalid, id, label)
	}
	plaintext, err := s.key.DecryptWithContext(secret.Ciphertext(ciphertext), purpose, id)
	if err != nil {
		return nil, fmt.Errorf("store: decrypt git sync %q %s: %w", id, label, err)
	}
	return plaintext, nil
}

func (s *Store) sealOptionalGitSyncSecret(id string, plaintext []byte, purpose, label string) (secret.Ciphertext, error) {
	if len(plaintext) == 0 {
		return nil, nil
	}
	if s.key == nil {
		return nil, fmt.Errorf("store: create git sync: %w", ErrNoSecretKey)
	}
	sealed, err := s.key.EncryptWithContext(plaintext, purpose, id)
	if err != nil {
		return nil, fmt.Errorf("store: seal git sync %s: %w", label, err)
	}
	return sealed, nil
}

func validateGitSyncPollInterval(seconds int) error {
	if seconds < 0 || (seconds > 0 && seconds < 60) {
		return fmt.Errorf("%w: git sync poll_interval_sec must be 0 (disabled) or at least 60, got %d",
			ErrInvalid, seconds)
	}
	return nil
}

func normalizeLastPlan(raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("%w: git sync last_plan_json is not valid JSON: %v", ErrInvalid, err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("%w: git sync last_plan_json is not encodable: %v", ErrInvalid, err)
	}
	return json.RawMessage(encoded), nil
}

func scanGitSync(row scanner, id string) (*GitSync, secret.Ciphertext, secret.Ciphertext, error) {
	var (
		sync                                 GitSync
		scanPathsJSON, authType              string
		authCiphertext, webhookCiphertext    []byte
		pollInterval                         int
		autoApply, autoApplyDeletes, enabled int
		lastPlanJSON                         string
		lastSyncedAt                         sql.NullString
		providerID                           sql.NullString
		webhookEnabled, sopsEnabled          int
		createdAt, updatedAt                 string
	)
	if err := row.Scan(&sync.ID, &sync.Name, &sync.RepoURL, &sync.Branch, &scanPathsJSON,
		&authType, &authCiphertext, &webhookCiphertext, &pollInterval,
		&autoApply, &autoApplyDeletes, &enabled, &sync.LastCommitSHA,
		&sync.LastStatus, &sync.LastError, &lastPlanJSON, &lastSyncedAt, &providerID,
		&webhookEnabled, &sync.RemoteHeadSHA, &sopsEnabled,
		&createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, nil, nil, ErrNotFound
			}
			return nil, nil, nil, fmt.Errorf("store: git sync %q: %w", id, ErrNotFound)
		}
		return nil, nil, nil, fmt.Errorf("store: scan git sync: %w", err)
	}
	var err error
	if sync.ScanPaths, err = parseStringList("git sync scan_paths", scanPathsJSON); err != nil {
		return nil, nil, nil, err
	}
	if sync.ScanPaths == nil {
		sync.ScanPaths = []string{}
	}
	sync.AuthType = GitSyncAuthType(authType)
	sync.HasAuthSecret = len(authCiphertext) > 0
	sync.HasWebhookSecret = len(webhookCiphertext) > 0
	sync.PollIntervalSec = pollInterval
	sync.AutoApply = autoApply != 0
	sync.AutoApplyDeletes = autoApplyDeletes != 0
	sync.Enabled = enabled != 0
	sync.WebhookEnabled = webhookEnabled != 0
	sync.SopsEnabled = sopsEnabled != 0
	if providerID.Valid {
		sync.ProviderID = providerID.String
	}
	if strings.TrimSpace(lastPlanJSON) != "" {
		sync.LastPlan = append(json.RawMessage(nil), lastPlanJSON...)
	}
	if lastSyncedAt.Valid && strings.TrimSpace(lastSyncedAt.String) != "" {
		parsed, err := parseTextTimestamp("git sync", "last_synced_at", lastSyncedAt.String)
		if err != nil {
			return nil, nil, nil, err
		}
		sync.LastSyncedAt = &parsed
	}
	if sync.CreatedAt, err = parseTextTimestamp("git sync", "created_at", createdAt); err != nil {
		return nil, nil, nil, err
	}
	if sync.UpdatedAt, err = parseTextTimestamp("git sync", "updated_at", updatedAt); err != nil {
		return nil, nil, nil, err
	}
	return &sync, secret.Ciphertext(authCiphertext), secret.Ciphertext(webhookCiphertext), nil
}

// textTimestampLayout is a fixed-width UTC nanosecond layout. SQLite orders
// audit and git_sync timestamps as TEXT, so variable-width RFC3339Nano
// timestamps would not sort chronologically (for example ".5Z" vs ".123Z").
const textTimestampLayout = "2006-01-02T15:04:05.000000000Z"

func formatTextTimestamp(t time.Time) string {
	return t.UTC().Format(textTimestampLayout)
}

func parseTextTimestamp(kind, field, raw string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, fmt.Errorf("store: stored %s %s is not a timestamp: %w", kind, field, err)
	}
	return parsed.UTC(), nil
}

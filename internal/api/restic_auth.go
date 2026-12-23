package api

import (
	"context"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/store"
)

const (
	// maxRepositoryLastErrorLen caps the passive health cache error message.
	maxRepositoryLastErrorLen = 512
	// DefaultSnapshotRefreshInterval is the low-frequency silent refresh cadence
	// wired by cmd/server. It must stay shorter than core.DefaultSnapshotCacheTTL
	// so cached entries are refreshed before they expire and RepositoryIDs still
	// reports them. Config.SnapshotRefreshInterval=0 disables it.
	DefaultSnapshotRefreshInterval = time.Minute
)

// BuildResticRepository builds the core.Repository target for server-side
// restic invocations. For an external REST repository with configured Basic
// Auth it decrypts the sealed REST password and injects RESTIC_REST_USERNAME
// and RESTIC_REST_PASSWORD through the process environment slice (never argv,
// Location, logs or API responses). The decrypted REST password is returned so
// callers can add it to every sanitization secret list.
func BuildResticRepository(st *store.Store, repository *store.Repository, password []byte) (core.Repository, []byte, error) {
	target := core.Repository{Location: repository.Location, Password: string(password)}
	if repository.Type != store.RepoTypeREST {
		return target, nil, nil
	}
	username := strings.TrimSpace(repository.RestUsername)
	if username == "" || repository.RestPassword.Empty() {
		return target, nil, nil
	}
	restPassword, err := st.DecryptRepositoryRestPassword(repository)
	if err != nil {
		return core.Repository{}, nil, err
	}
	target.Env = []string{
		"RESTIC_REST_USERNAME=" + username,
		"RESTIC_REST_PASSWORD=" + string(restPassword),
	}
	return target, restPassword, nil
}

// resticRepositoryWithAuth builds a target for credentials not persisted yet
// (repository create and declarative onboarding).
func resticRepositoryWithAuth(location, password string, repoType store.RepoType, restUsername, restPassword string) core.Repository {
	target := core.Repository{Location: location, Password: password}
	if repoType != store.RepoTypeREST {
		return target
	}
	username := strings.TrimSpace(restUsername)
	if username == "" || restPassword == "" {
		return target
	}
	target.Env = []string{
		"RESTIC_REST_USERNAME=" + username,
		"RESTIC_REST_PASSWORD=" + restPassword,
	}
	return target
}

// sanitizeRepositoryError sanitizes and truncates an error message for the
// passive repository health cache or run error fields.
func sanitizeRepositoryError(message string, secrets ...[]byte) string {
	cleaned := strings.TrimSpace(sanitizeSecret(message, secrets...))
	if len(cleaned) <= maxRepositoryLastErrorLen {
		return cleaned
	}
	return strings.TrimSpace(cleaned[:maxRepositoryLastErrorLen])
}

// restAuthEnabled reports the derived REST Basic Auth state of a stored
// repository.
func restAuthEnabled(repository *store.Repository) bool {
	return repository != nil && repository.Type == store.RepoTypeREST &&
		strings.TrimSpace(repository.RestUsername) != "" && !repository.RestPassword.Empty()
}

func resolveCreateRestAuth(repoType store.RepoType, enabled *bool, username, password *string) (string, []byte, error) {
	var rawUser, rawPass string
	if username != nil {
		rawUser = strings.TrimSpace(*username)
	}
	if password != nil {
		rawPass = *password
	}
	enabledFlag := enabled != nil && *enabled
	if repoType == store.RepoTypeLocal {
		if enabledFlag || rawUser != "" || rawPass != "" {
			return "", nil, huma.Error400BadRequest("REST auth can only be configured for rest repositories")
		}
		return "", nil, nil
	}
	if !enabledFlag {
		if rawUser != "" || rawPass != "" {
			return "", nil, huma.Error400BadRequest("rest_auth_enabled must be true when REST credentials are provided")
		}
		return "", nil, nil
	}
	if rawUser == "" {
		return "", nil, huma.Error400BadRequest("rest_username must not be empty when rest_auth_enabled is true")
	}
	if strings.TrimSpace(rawPass) == "" {
		return "", nil, huma.Error400BadRequest("rest_password must not be empty when rest_auth_enabled is true")
	}
	return rawUser, []byte(rawPass), nil
}

func applyUpdateRestAuth(params *store.UpdateRepositoryParams, repoType store.RepoType, current *store.Repository, enabled *bool, username, password *string) error {
	var rawUser string
	userProvided := username != nil
	if username != nil {
		rawUser = strings.TrimSpace(*username)
	}
	var newPassword []byte
	passProvided := password != nil && *password != ""
	if passProvided {
		newPassword = []byte(*password)
	}
	if repoType == store.RepoTypeLocal {
		if (enabled != nil && *enabled) || (userProvided && rawUser != "") || passProvided {
			return huma.Error400BadRequest("REST auth can only be configured for rest repositories")
		}
		return nil
	}
	existingEnabled := restAuthEnabled(current)
	existingHasPass := !current.RestPassword.Empty()
	if enabled != nil && !*enabled {
		empty := ""
		params.RestUsername = &empty
		params.ClearRestPassword = true
		return nil
	}
	targetUser := strings.TrimSpace(current.RestUsername)
	if userProvided {
		targetUser = rawUser
	}
	wantEnabled := existingEnabled
	if enabled != nil && *enabled {
		wantEnabled = true
	} else if enabled == nil && (userProvided || passProvided) && !existingEnabled {
		if targetUser != "" && (len(newPassword) > 0 || existingHasPass) {
			wantEnabled = true
		}
	}
	if !wantEnabled {
		if targetUser != "" || len(newPassword) > 0 {
			return huma.Error400BadRequest("rest_auth_enabled must be true when REST credentials are provided")
		}
		return nil
	}
	if targetUser == "" {
		return huma.Error400BadRequest("rest_username must not be empty when rest_auth_enabled is true")
	}
	if len(newPassword) == 0 && !existingHasPass {
		return huma.Error400BadRequest("rest_password must not be empty when rest_auth_enabled is true")
	}
	if userProvided {
		params.RestUsername = &targetUser
	}
	if len(newPassword) > 0 {
		params.RestPassword = newPassword
	}
	return nil
}

const repositoryStatusWriteTimeout = 5 * time.Second

// updateRepositoryStatusBestEffort writes the passive repository health cache
// without ever failing the HTTP request that triggered it.
func (s *Server) updateRepositoryStatusBestEffort(ctx context.Context, repoID string, params store.UpdateRepositoryStatusParams) {
	if s == nil || s.store == nil || strings.TrimSpace(repoID) == "" {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), repositoryStatusWriteTimeout)
	defer cancel()
	if _, err := s.store.UpdateRepositoryStatus(writeCtx, repoID, params); err != nil {
		if s.logger != nil {
			s.logger.Warn("update repository status cache failed", "repo_id", repoID, "error", err)
		}
	}
}

func (s *Server) recordRepositoryReachable(ctx context.Context, repoID string, snapshotCount int, usedBytes int64, now time.Time) {
	if ctx != nil && ctx.Err() != nil {
		return
	}
	status := store.RepoHealthHealthy
	empty := ""
	s.updateRepositoryStatusBestEffort(ctx, repoID, store.UpdateRepositoryStatusParams{
		SnapshotCount: &snapshotCount,
		UsedBytes:     &usedBytes,
		LastStatus:    &status,
		LastError:     &empty,
		LastCheckedAt: &now,
	})
}

func (s *Server) recordRepositoryUnreachable(ctx context.Context, repoID, message string, secrets ...[]byte) {
	if ctx != nil && ctx.Err() != nil {
		return
	}
	status := store.RepoHealthUnreachable
	sanitized := sanitizeRepositoryError(message, secrets...)
	now := time.Now().UTC()
	s.updateRepositoryStatusBestEffort(ctx, repoID, store.UpdateRepositoryStatusParams{
		LastStatus:    &status,
		LastError:     &sanitized,
		LastCheckedAt: &now,
	})
}

// repositoryRestAuth is the resolved REST Basic Auth state from declarative
// YAML. password is transient plaintext and empty when an update preserves the
// existing sealed ciphertext.
type repositoryRestAuth struct {
	enabled  bool
	username string
	password string
}

func resolveRepositoryRestAuth(ctx context.Context, spec declarative.RepositorySpec, repoType store.RepoType, existing *store.Repository) (repositoryRestAuth, error) {
	if repoType != store.RepoTypeREST {
		if spec.RestAuthEnabled || strings.TrimSpace(spec.RestUsername) != "" || spec.RestPassword != "" {
			return repositoryRestAuth{}, huma.Error400BadRequest("REST auth can only be configured for rest repositories")
		}
		return repositoryRestAuth{}, nil
	}
	if !spec.RestAuthEnabled {
		if strings.TrimSpace(spec.RestUsername) != "" || spec.RestPassword != "" {
			return repositoryRestAuth{}, huma.Error400BadRequest("rest_auth_enabled must be true when REST credentials are provided")
		}
		return repositoryRestAuth{}, nil
	}
	username := strings.TrimSpace(spec.RestUsername)
	if username == "" {
		return repositoryRestAuth{}, huma.Error400BadRequest("rest_username must not be empty when rest_auth_enabled is true")
	}
	password := ""
	if spec.RestPassword != "" {
		resolved, err := declarative.ResolveSecret(ctx, spec.RestPassword, nil)
		if err != nil {
			return repositoryRestAuth{}, huma.Error400BadRequest("invalid repository rest_password: " + err.Error())
		}
		if strings.TrimSpace(resolved) == "" {
			return repositoryRestAuth{}, huma.Error400BadRequest("rest_password must not be empty when rest_auth_enabled is true")
		}
		password = resolved
	}
	hasExisting := existing != nil && existing.Type == store.RepoTypeREST && !existing.RestPassword.Empty()
	if password == "" && !hasExisting {
		return repositoryRestAuth{}, huma.Error400BadRequest("rest_password must not be empty when rest_auth_enabled is true")
	}
	return repositoryRestAuth{enabled: true, username: username, password: password}, nil
}

func applyDeclarativeRestAuth(params *store.UpdateRepositoryParams, repoType store.RepoType, auth repositoryRestAuth) {
	if repoType != store.RepoTypeREST {
		return
	}
	if !auth.enabled {
		empty := ""
		params.RestUsername = &empty
		params.ClearRestPassword = true
		return
	}
	username := auth.username
	params.RestUsername = &username
	if auth.password != "" {
		params.RestPassword = []byte(auth.password)
	}
}

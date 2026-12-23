package sync

import (
	"context"
	"fmt"
	"strings"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/store"
)

// repositoryRestAuth is the resolved desired REST Basic Auth state for one
// declarative repository.
type repositoryRestAuth struct {
	Enabled          bool
	Username         string
	Password         string
	PasswordProvided bool
}

// resolveRepositoryRestAuth applies the same desired-state semantics as the
// API YAML onboarding path: REST auth is valid only for type=rest; enabling it
// requires a username and either a provided password or an existing sealed
// password on update. Every resolved or decrypted plaintext is registered with
// red immediately, before it can appear in an error or log.
func resolveRepositoryRestAuth(ctx context.Context, st *store.Store, resolver declarative.SecretValueResolver, red *redactor, spec declarative.RepositorySpec, repoType store.RepoType, existing *store.Repository) (repositoryRestAuth, error) {
	if repoType != store.RepoTypeREST {
		if spec.RestAuthEnabled || strings.TrimSpace(spec.RestUsername) != "" || spec.RestPassword != "" {
			return repositoryRestAuth{}, fmt.Errorf("%w: repository %q of type local cannot configure REST auth", ErrValidation, spec.Name)
		}
		return repositoryRestAuth{}, nil
	}
	if !spec.RestAuthEnabled {
		if strings.TrimSpace(spec.RestUsername) != "" || spec.RestPassword != "" {
			return repositoryRestAuth{}, fmt.Errorf("%w: repository %q rest_username/rest_password require rest_auth_enabled: true", ErrValidation, spec.Name)
		}
		return repositoryRestAuth{}, nil
	}
	username := strings.TrimSpace(spec.RestUsername)
	if username == "" {
		return repositoryRestAuth{}, fmt.Errorf("%w: repository %q rest_username must not be empty when rest_auth_enabled is true", ErrValidation, spec.Name)
	}
	auth := repositoryRestAuth{Enabled: true, Username: username}
	if spec.RestPassword != "" {
		resolved, err := declarative.ResolveSecret(ctx, spec.RestPassword, resolver)
		if err != nil {
			return repositoryRestAuth{}, fmt.Errorf("repository %q rest_password: %w", spec.Name, err)
		}
		red.add(resolved)
		if strings.TrimSpace(resolved) == "" {
			return repositoryRestAuth{}, fmt.Errorf("%w: repository %q rest_password must not be empty when rest_auth_enabled is true", ErrValidation, spec.Name)
		}
		auth.Password = resolved
		auth.PasswordProvided = true
		return auth, nil
	}
	if existing != nil && existing.Type == store.RepoTypeREST && !existing.RestPassword.Empty() {
		decrypted, err := st.DecryptRepositoryRestPassword(existing)
		if err != nil {
			return repositoryRestAuth{}, fmt.Errorf("decrypt repository %q REST password: %w", spec.Name, err)
		}
		auth.Password = string(decrypted)
		red.add(auth.Password)
		return auth, nil
	}
	return repositoryRestAuth{}, fmt.Errorf("%w: repository %q rest_password must not be empty when rest_auth_enabled is true", ErrValidation, spec.Name)
}

func (a repositoryRestAuth) env() []string {
	if !a.Enabled {
		return nil
	}
	return []string{
		"RESTIC_REST_USERNAME=" + a.Username,
		"RESTIC_REST_PASSWORD=" + a.Password,
	}
}

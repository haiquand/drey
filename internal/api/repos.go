package api

import (
	"errors"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/store"
)

// repositoryResponse is the only representation of a repository that leaves the
// process. Password is always masked and the sealed ciphertext is never exposed.
type repositoryResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Location  string    `json:"location"`
	ManagedBy string    `json:"managed_by"`
	Origin    string    `json:"origin"`
	Password  string    `json:"password"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type repositoryListResponse struct {
	Repositories []repositoryResponse `json:"repositories"`
}

func toRepositoryResponse(repository *store.Repository) repositoryResponse {
	return repositoryResponse{
		ID:        repository.ID,
		Name:      repository.Name,
		Type:      string(repository.Type),
		Location:  repository.Location,
		ManagedBy: repository.ManagedBy,
		Origin:    string(repository.Origin),
		Password:  maskedPassword,
		CreatedAt: repository.CreatedAt,
		UpdatedAt: repository.UpdatedAt,
	}
}

type createRepositoryRequest struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Location  string `json:"location"`
	ManagedBy string `json:"managed_by,omitempty"`
	Origin    string `json:"origin"`
	Password  string `json:"password"`
}

type updateRepositoryRequest struct {
	Name      *string `json:"name,omitempty"`
	Location  *string `json:"location,omitempty"`
	ManagedBy *string `json:"managed_by,omitempty"`
	Password  *string `json:"password,omitempty"`
}

func requiredText(field, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", errors.New(field + " must not be empty")
	}
	return trimmed, nil
}

func trimmedPointer(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	return &trimmed
}

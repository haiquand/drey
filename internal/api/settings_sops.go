package api

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

const (
	envSopsAgeKeyFile = "SOPS_AGE_KEY_FILE"
	envSopsAgeKey     = "SOPS_AGE_KEY"
)

type sopsKeyResponse struct {
	Configured bool       `json:"configured"`
	Source     string     `json:"source"`
	EnvVar     string     `json:"env_var,omitempty"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
}

type sopsKeyOutput struct{ Body sopsKeyResponse }

type updateSopsKeyRequest struct {
	PrivateKey string `json:"private_key"`
}

type updateSopsKeyInput struct{ Body updateSopsKeyRequest }

func (s *Server) registerSopsKeyOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getSopsKeySettings",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/settings/sops-key",
		Summary:     "Get SOPS age private key status",
		Tags:        []string{"settings"},
	}, s.getSopsKey)
	huma.Register(api, huma.Operation{
		OperationID:  "updateSopsKeySettings",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/settings/sops-key",
		Summary:      "Store a SOPS age private key (never returned)",
		Tags:         []string{"settings"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateSopsKey)
	huma.Register(api, huma.Operation{
		OperationID:   "deleteSopsKeySettings",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/settings/sops-key",
		Summary:       "Delete the stored SOPS age private key",
		Tags:          []string{"settings"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteSopsKey)
}

func sopsAgeEnvSource() (envVar string, active bool) {
	if strings.TrimSpace(os.Getenv(envSopsAgeKeyFile)) != "" {
		return envSopsAgeKeyFile, true
	}
	if strings.TrimSpace(os.Getenv(envSopsAgeKey)) != "" {
		return envSopsAgeKey, true
	}
	return "", false
}

func (s *Server) currentSopsKeyResponse(ctx context.Context) (sopsKeyResponse, error) {
	if envVar, active := sopsAgeEnvSource(); active {
		return sopsKeyResponse{Configured: true, Source: "env", EnvVar: envVar}, nil
	}
	configured, updatedAt, err := s.store.GetSopsAgeKey(ctx)
	if err != nil {
		return sopsKeyResponse{}, apiError(err)
	}
	if configured {
		return sopsKeyResponse{Configured: true, Source: "stored", UpdatedAt: updatedAt}, nil
	}
	return sopsKeyResponse{Configured: false, Source: "none"}, nil
}

func validateSopsAgePrivateKey(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", huma.Error400BadRequest("private_key must not be empty")
	}
	if len(trimmed) > 4096 {
		return "", huma.Error400BadRequest("private_key is too long")
	}
	if !strings.HasPrefix(trimmed, "AGE-SECRET-KEY-1") {
		return "", huma.Error400BadRequest("private_key must be a single AGE-SECRET-KEY-1... key")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", huma.Error400BadRequest("private_key must be a single line without whitespace")
	}
	for i := 0; i < len(trimmed); i++ {
		if b := trimmed[i]; b < 0x20 || b == 0x7f {
			return "", huma.Error400BadRequest("private_key must not contain control characters")
		}
	}
	return trimmed, nil
}

func (s *Server) getSopsKey(ctx context.Context, _ *struct{}) (*sopsKeyOutput, error) {
	response, err := s.currentSopsKeyResponse(ctx)
	if err != nil {
		return nil, err
	}
	return &sopsKeyOutput{Body: response}, nil
}

func (s *Server) updateSopsKey(ctx context.Context, in *updateSopsKeyInput) (*sopsKeyOutput, error) {
	if envVar, active := sopsAgeEnvSource(); active {
		return nil, huma.Error409Conflict("SOPS age key is locked by the " + envVar + " environment variable")
	}
	privateKey, err := validateSopsAgePrivateKey(in.Body.PrivateKey)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.SetSopsAgeKey(ctx, []byte(privateKey)); err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "settings.sops_key.update", "app_setting", "sops_age_private_key", "sops_age_private_key", map[string]any{
		"source": "stored",
	})
	response, err := s.currentSopsKeyResponse(ctx)
	if err != nil {
		return nil, err
	}
	return &sopsKeyOutput{Body: response}, nil
}

func (s *Server) deleteSopsKey(ctx context.Context, _ *struct{}) (*deleteOutput, error) {
	if envVar, active := sopsAgeEnvSource(); active {
		return nil, huma.Error409Conflict("SOPS age key is locked by the " + envVar + " environment variable")
	}
	if err := s.store.DeleteSopsAgeKey(ctx); err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "settings.sops_key.delete", "app_setting", "sops_age_private_key", "sops_age_private_key", map[string]any{
		"source": "stored",
	})
	return &deleteOutput{}, nil
}

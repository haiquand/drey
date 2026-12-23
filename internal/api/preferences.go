package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

type preferencesDocument struct {
	Language    string `json:"language"`
	Theme       string `json:"theme"`
	TimeDisplay string `json:"time_display"`
	TimeFormat  string `json:"time_format"`
	Timezone    string `json:"timezone"`
}

// preferencesRequest makes fields optional on the wire so partial setup
// preferences and invalid-value requests reach the handler (returning 400
// rather than Huma's generic 422).
type preferencesRequest struct {
	Language    string `json:"language,omitempty"`
	Theme       string `json:"theme,omitempty"`
	TimeDisplay string `json:"time_display,omitempty"`
	TimeFormat  string `json:"time_format,omitempty"`
	Timezone    string `json:"timezone,omitempty"`
}

type preferencesInput struct{ Body preferencesRequest }
type preferencesOutput struct{ Body preferencesDocument }

func toPreferencesDocument(prefs store.OwnerPreferences) preferencesDocument {
	return preferencesDocument{
		Language:    prefs.Language,
		Theme:       prefs.Theme,
		TimeDisplay: prefs.TimeDisplay,
		TimeFormat:  prefs.TimeFormat,
		Timezone:    prefs.Timezone,
	}
}

func fromPreferencesRequest(doc preferencesRequest) store.OwnerPreferences {
	return store.OwnerPreferences{
		Language:    doc.Language,
		Theme:       doc.Theme,
		TimeDisplay: doc.TimeDisplay,
		TimeFormat:  doc.TimeFormat,
		Timezone:    doc.Timezone,
	}
}

func fromPreferencesDocument(doc preferencesDocument) store.OwnerPreferences {
	return store.OwnerPreferences{
		Language:    doc.Language,
		Theme:       doc.Theme,
		TimeDisplay: doc.TimeDisplay,
		TimeFormat:  doc.TimeFormat,
		Timezone:    doc.Timezone,
	}
}

func (s *Server) registerPreferencesOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getOwnerPreferences",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/auth/preferences",
		Summary:     "Get owner UI preferences",
		Tags:        []string{"auth"},
	}, s.getOwnerPreferences)
	huma.Register(api, huma.Operation{
		OperationID:  "updateOwnerPreferences",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/auth/preferences",
		Summary:      "Replace owner UI preferences",
		Tags:         []string{"auth"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateOwnerPreferences)
}

func (s *Server) getOwnerPreferences(ctx context.Context, _ *struct{}) (*preferencesOutput, error) {
	prefs, err := s.store.GetOwnerPreferences(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	return &preferencesOutput{Body: toPreferencesDocument(*prefs)}, nil
}

func (s *Server) updateOwnerPreferences(ctx context.Context, in *preferencesInput) (*preferencesOutput, error) {
	normalized, err := store.NormalizeOwnerPreferences(fromPreferencesRequest(in.Body))
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	updated, err := s.store.SetOwnerPreferences(ctx, normalized)
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "preferences.update", "owner_account", "1", "owner", map[string]any{
		"language":     updated.Language,
		"theme":        updated.Theme,
		"time_display": updated.TimeDisplay,
		"time_format":  updated.TimeFormat,
		"timezone":     updated.Timezone,
	})
	return &preferencesOutput{Body: toPreferencesDocument(*updated)}, nil
}

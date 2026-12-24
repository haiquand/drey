package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestValidationErrorsNeverEchoPasswords covers the Huma ErrorModel leak: for
// 400/422 responses Huma echoes the offending request value in errors[].value,
// which can be the plaintext repository password. The response transformer must
// strip it in every code path.
func TestValidationErrorsNeverEchoPasswords(t *testing.T) {
	t.Parallel()
	const password = "leaky-password-value-0123456789"
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("redaction", "/srv/restic/redaction", password)

	validCreate := func(mutate func(map[string]any)) map[string]any {
		payload := map[string]any{
			"name":     "redaction-new",
			"type":     "local",
			"location": "/srv/restic/redaction-new",
			"origin":   "init",
			"password": password,
		}
		if mutate != nil {
			mutate(payload)
		}
		return payload
	}

	tests := []struct {
		name       string
		method     string
		path       string
		body       any
		wantStatus int
	}{
		{
			name:   "post malformed json with password",
			method: http.MethodPost,
			path:   "/api/v1/repos",
			// Missing closing brace: the decoder error must not echo the body.
			body:       `{"name":"x","type":"local","location":"/srv/x","origin":"init","password":"` + password + `"`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:   "post wrong password type",
			method: http.MethodPost,
			path:   "/api/v1/repos",
			body: validCreate(func(payload map[string]any) {
				payload["password"] = []string{password}
			}),
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name:   "post unknown field with password",
			method: http.MethodPost,
			path:   "/api/v1/repos",
			body: validCreate(func(payload map[string]any) {
				payload["unknown_field"] = "x"
			}),
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name:   "patch invalid body with password",
			method: http.MethodPatch,
			path:   "/api/v1/repos/" + repository.ID,
			body: map[string]any{
				"password":      password,
				"unknown_field": true,
			},
			wantStatus: http.StatusUnprocessableEntity,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.request(tc.method, tc.path, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			body := rec.Body.String()
			if strings.Contains(body, password) {
				t.Fatalf("response leaks the plaintext password: %s", body)
			}
			if strings.Contains(body, `"value"`) {
				t.Fatalf("response still echoes request values: %s", body)
			}
			var model map[string]any
			if err := json.Unmarshal([]byte(body), &model); err != nil {
				t.Fatalf("response is not a JSON error model: %v (%s)", err, body)
			}
			if _, ok := model["status"]; !ok {
				t.Fatalf("response is not a problem+json error: %s", body)
			}
			if details, ok := model["errors"].([]any); ok {
				for _, detail := range details {
					entry, ok := detail.(map[string]any)
					if ok {
						if _, leaked := entry["value"]; leaked {
							t.Fatalf("errors[].value is still present: %s", body)
						}
					}
				}
			}
		})
	}
}

// TestValidationErrorsKeepUsefulDetails guards against the transformer eating
// the whole error: messages must survive, only values are removed.
func TestValidationErrorsKeepUsefulDetails(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":          "detail-check",
		"type":          "local",
		"location":      "/srv/restic/detail-check",
		"origin":        "init",
		"password":      "password",
		"unknown_field": true,
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "unknown_field") && !strings.Contains(strings.ToLower(body), "unknown") {
		t.Fatalf("error message lost the unknown-field detail: %s", body)
	}
}

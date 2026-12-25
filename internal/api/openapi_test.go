package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

// openAPIGoldenPath is the checked-in OpenAPI 3.1 document consumed by
// openapi-typescript. Regenerate it with:
//
//	UPDATE_OPENAPI=1 go test ./internal/api -run TestOpenAPISpec
const openAPIGoldenPath = "openapi.json"

// TestOpenAPISpec is the deterministic export helper and validation test for
// the Huma-generated OpenAPI 3.1 contract.
func TestOpenAPISpec(t *testing.T) {
	env := newTestEnv(t)
	document, err := env.server.OpenAPIJSON()
	if err != nil {
		t.Fatalf("OpenAPIJSON() error = %v", err)
	}
	second, err := env.server.OpenAPIJSON()
	if err != nil {
		t.Fatalf("OpenAPIJSON() second call error = %v", err)
	}
	if !bytes.Equal(document, second) {
		t.Fatal("OpenAPIJSON() is not deterministic")
	}

	var spec map[string]any
	if err := json.Unmarshal(document, &spec); err != nil {
		t.Fatalf("OpenAPI document is not valid JSON: %v", err)
	}
	if got := spec["openapi"]; got != "3.1.0" {
		t.Fatalf("openapi = %v, want 3.1.0", got)
	}
	info, ok := spec["info"].(map[string]any)
	if !ok {
		t.Fatal("missing info object")
	}
	if info["title"] != "Drey control plane API" || info["version"] != "1.0.0" {
		t.Fatalf("info = %v", info)
	}

	paths, ok := spec["paths"].(map[string]any)
	if !ok {
		t.Fatal("missing paths object")
	}
	wantOperations := map[string][]string{
		"/api/v1/version":                                {"get"},
		"/api/v1/auth/status":                            {"get"},
		"/api/v1/auth/setup":                             {"post"},
		"/api/v1/auth/login":                             {"post"},
		"/api/v1/auth/logout":                            {"post"},
		"/api/v1/auth/password":                          {"post"},
		"/api/v1/auth/tokens":                            {"get", "post"},
		"/api/v1/auth/tokens/{id}":                       {"delete"},
		"/api/v1/auth/preferences":                       {"get", "put"},
		"/api/v1/settings/system":                        {"get", "put"},
		"/api/v1/settings/notifications":                 {"get", "put"},
		"/api/v1/settings/notifications/test":            {"post"},
		"/api/v1/settings/sops-key":                      {"get", "put", "delete"},
		"/api/v1/backups/pause-all":                      {"post"},
		"/api/v1/backups/resume-all":                     {"post"},
		"/api/v1/state":                                  {"get"},
		"/api/v1/repos":                                  {"get", "post"},
		"/api/v1/repos/{repoID}":                         {"get", "patch", "delete"},
		"/api/v1/repos/validate-path":                    {"post"},
		"/api/v1/repos/{repoID}/tokens":                  {"get", "post"},
		"/api/v1/repos/{repoID}/tokens/{tokenID}":        {"delete"},
		"/api/v1/repos/{repoID}/snapshots":               {"get"},
		"/api/v1/backups":                                {"get", "post"},
		"/api/v1/backups/{backupID}":                     {"get", "patch", "delete"},
		"/api/v1/backups/{backupID}/backup":              {"post"},
		"/api/v1/jobs":                                   {"get"},
		"/api/v1/jobs/{id}":                              {"get"},
		"/api/v1/jobs/{id}/run":                          {"post"},
		"/api/v1/jobs/{id}/yaml":                         {"get"},
		"/api/v1/job-runs":                               {"get"},
		"/api/v1/job-runs/{id}":                          {"get"},
		"/api/v1/job-runs/{id}/cancel":                   {"post"},
		"/api/v1/job-runs/{id}/steps/{step_id}/approve":  {"post"},
		"/api/v1/job-runs/{id}/steps/{step_id}/reject":   {"post"},
		"/api/v1/hooks":                                  {"get", "post"},
		"/api/v1/hooks/test":                             {"post"},
		"/api/v1/hooks/{id}":                             {"get", "put", "delete"},
		"/api/v1/hooks/{id}/test":                        {"post"},
		"/api/v1/runs":                                   {"get"},
		"/api/v1/activity/runs":                          {"get"},
		"/api/v1/runs/{runID}":                           {"get"},
		"/api/v1/runs/{runID}/cancel":                    {"post"},
		"/api/v1/runs/{runID}/log":                       {"get"},
		"/api/v1/repos/{repoID}/snapshots/{snapId}/tree": {"get"},
		"/api/v1/repos/{repoID}/restore":                 {"post"},
		"/api/v1/repos/{repoID}/unlock":                  {"post"},
		"/api/v1/sources":                                {"get", "post"},
		"/api/v1/sources/{id}":                           {"get", "put", "delete"},
		"/api/v1/agents":                                 {"get", "post"},
		"/api/v1/agents/{agentID}":                       {"get", "delete"},
		"/api/v1/agents/{agentID}/revoke":                {"post"},
		"/api/v1/agents/{agentID}/grants":                {"get"},
		"/api/v1/agents/{agentID}/grants/{repoID}":       {"put", "delete"},
		"/api/v1/agents/{agentID}/fs/tree":               {"get"},
		"/api/v1/fs/tree":                                {"get"},
		"/api/v1/syncs":                                  {"get", "post"},
		"/api/v1/syncs/{id}":                             {"get", "patch", "delete"},
		"/api/v1/syncs/{id}/rotate-webhook-secret":       {"post"},
		"/api/v1/syncs/{id}/plan":                        {"post"},
		"/api/v1/syncs/{id}/apply":                       {"post"},
		"/api/v1/syncs/{id}/audits":                      {"get"},
		"/api/v1/audits":                                 {"get"},
	}
	for path, methods := range wantOperations {
		item, ok := paths[path].(map[string]any)
		if !ok {
			t.Fatalf("path %q is missing from the OpenAPI document", path)
		}
		for _, method := range methods {
			if _, ok := item[method]; !ok {
				t.Fatalf("operation %s %s is missing", method, path)
			}
		}
	}
	// Retired Job CRUD/import/update/format routes and duplicate backup PUT
	// alias must not reappear in the OpenAPI contract.
	removedOperations := map[string][]string{
		"/api/v1/jobs":               {"post"},
		"/api/v1/jobs/{id}":          {"put", "delete"},
		"/api/v1/jobs/import-yaml":   {"post"},
		"/api/v1/jobs/format-yaml":   {"post"},
		"/api/v1/jobs/{id}/yaml":     {"put"},
		"/api/v1/backups/{backupID}": {"put"},
	}
	for path, methods := range removedOperations {
		item, ok := paths[path].(map[string]any)
		if !ok {
			continue
		}
		for _, method := range methods {
			if _, ok := item[method]; ok {
				t.Fatalf("removed operation %s %s must not be in the OpenAPI contract", method, path)
			}
		}
	}
	// SSE, the streaming file download and /healthz are intentionally outside
	// the typed JSON contract.
	for _, streaming := range []string{
		"/api/v1/runs/{runID}/events",
		"/api/v1/repos/{repoID}/snapshots/{snapId}/file",
	} {
		if _, ok := paths[streaming]; ok {
			t.Fatalf("%s must not be part of the JSON API contract", streaming)
		}
	}

	components, ok := spec["components"].(map[string]any)
	if !ok {
		t.Fatal("missing components object")
	}
	schemes, ok := components["securitySchemes"].(map[string]any)
	if !ok {
		t.Fatal("missing securitySchemes")
	}
	bearer, ok := schemes["bearerAuth"].(map[string]any)
	if !ok {
		t.Fatal("missing bearerAuth security scheme")
	}
	if bearer["type"] != "http" || bearer["scheme"] != "bearer" {
		t.Fatalf("bearerAuth = %v", bearer)
	}
	security, ok := spec["security"].([]any)
	if !ok || len(security) == 0 {
		t.Fatal("missing global security requirement")
	}
	if _, ok := security[0].(map[string]any)["bearerAuth"]; !ok {
		t.Fatalf("security = %v, want bearerAuth", security)
	}

	// Every $ref must resolve inside the document, otherwise generated clients
	// break on dangling schemas.
	schemas, _ := components["schemas"].(map[string]any)
	for _, ref := range collectRefs(spec) {
		const prefix = "#/components/schemas/"
		if !strings.HasPrefix(ref, prefix) {
			t.Fatalf("unexpected $ref %q", ref)
		}
		name := strings.TrimPrefix(ref, prefix)
		if _, ok := schemas[name]; !ok {
			t.Fatalf("dangling $ref %q", ref)
		}
	}

	if os.Getenv("UPDATE_OPENAPI") == "1" {
		if err := os.WriteFile(openAPIGoldenPath, document, 0o644); err != nil {
			t.Fatalf("writing %s: %v", openAPIGoldenPath, err)
		}
	}
	golden, err := os.ReadFile(openAPIGoldenPath)
	if err != nil {
		t.Fatalf("read %s: %v (run UPDATE_OPENAPI=1 go test ./internal/api -run TestOpenAPISpec)", openAPIGoldenPath, err)
	}
	if !bytes.Equal(document, golden) {
		t.Fatalf("%s is out of date; run UPDATE_OPENAPI=1 go test ./internal/api -run TestOpenAPISpec", openAPIGoldenPath)
	}
}

func TestOpenAPIEndpointIsServed(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	expected, err := env.server.OpenAPIJSON()
	if err != nil {
		t.Fatalf("OpenAPIJSON() error = %v", err)
	}

	rec := env.request(http.MethodGet, "/api/v1/openapi.json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "openapi+json") {
		t.Fatalf("Content-Type = %q, want an openapi+json type", ct)
	}
	var served, want any
	if err := json.Unmarshal(rec.Body.Bytes(), &served); err != nil {
		t.Fatalf("served document is not JSON: %v", err)
	}
	if err := json.Unmarshal(expected, &want); err != nil {
		t.Fatalf("exported document is not JSON: %v", err)
	}
	if !reflect.DeepEqual(served, want) {
		t.Fatal("served OpenAPI document differs from the exported document")
	}
}

// TestOpenAPIEndpointSchemaDocumentsArePublic proves the schema-only OpenAPI
// document is reachable by the public /docs UI even when admin auth is enabled.
func TestOpenAPIEndpointSchemaDocumentsArePublic(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)
	if rec := env.request(http.MethodGet, "/api/v1/openapi.json", nil); rec.Code != http.StatusOK {
		t.Fatalf("unauthenticated document status = %d, want 200", rec.Code)
	}
	if rec := env.request(http.MethodGet, "/api/v1/openapi.yaml", nil); rec.Code != http.StatusOK {
		t.Fatalf("unauthenticated YAML document status = %d, want 200", rec.Code)
	}
	if rec := env.request(http.MethodGet, "/api/v1/state", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated state status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", ownerToken); rec.Code != http.StatusOK {
		t.Fatalf("authenticated state status = %d, want 200", rec.Code)
	}
}

func collectRefs(value any) []string {
	var refs []string
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if key == "$ref" {
				if ref, ok := child.(string); ok {
					refs = append(refs, ref)
				}
				continue
			}
			refs = append(refs, collectRefs(child)...)
		}
	case []any:
		for _, child := range typed {
			refs = append(refs, collectRefs(child)...)
		}
	}
	return refs
}

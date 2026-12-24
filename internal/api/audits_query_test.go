package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestAuditsMultiTypeAndKeywordFilters(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	records := []store.RecordAuditParams{
		{
			Actor: "admin", Action: "repo.create", ResourceType: "repository",
			ResourceID: "repo-1", ResourceName: "prod-repo", Status: store.AuditStatusSucceeded,
			Detail: map[string]any{"name": "prod-repo"},
		},
		{
			Actor: "admin", Action: "token.create", ResourceType: "repo_token",
			ResourceID: "tok-1", ResourceName: "laptop-token", Status: store.AuditStatusSucceeded,
			Detail: map[string]any{"prefix": "drey_rp_abc"},
		},
		{
			Actor: "gitops:prod", Action: "token.revoke", ResourceType: "repo_token",
			ResourceID: "tok-2", ResourceName: "old-token", Status: store.AuditStatusFailed,
			Trigger: store.AuditTriggerSystem, ErrorMsg: "rotation pending approval",
			Detail: map[string]any{"marker": "detail-marker"},
		},
		{
			Actor: "admin", Action: "api_token.create", ResourceType: "owner_api_token",
			ResourceID: "pat-1", ResourceName: "ci-token", Status: store.AuditStatusSucceeded,
		},
		{
			Actor: "admin", Action: "settings.notifications.update", ResourceType: "app_setting",
			ResourceID: "notify", ResourceName: "global_notification_webhook",
			Trigger: store.AuditTriggerPoll, Status: store.AuditStatusSucceeded,
			Detail: map[string]any{"channel": "alerts"},
		},
		{
			Actor: "admin", Action: "git_provider.create", ResourceType: "git_provider",
			ResourceID: "gp-1", ResourceName: "gitea", Trigger: store.AuditTriggerSystem,
			Status: store.AuditStatusSucceeded,
		},
	}
	for _, params := range records {
		if _, err := env.store.RecordAudit(ctx, params); err != nil {
			t.Fatalf("RecordAudit(%s) error = %v", params.Action, err)
		}
	}

	// Multi-type group filter keeps legacy resource_type untouched while
	// returning all grouped records and paginating over the filtered total.
	rec := env.request(http.MethodGet, "/api/v1/audits?resource_types=repository,repo_token&limit=1&offset=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("multi-type audits status = %d: %s", rec.Code, rec.Body.String())
	}
	var body auditListResponse
	decodeBody(t, rec, &body)
	if body.Total != 3 || len(body.Audits) != 1 {
		t.Fatalf("multi-type audits page = %+v, want total 3 len 1", body)
	}
	if body.Audits[0].ResourceType != "repo_token" {
		t.Fatalf("multi-type page item = %+v, want repo_token newest middle row", body.Audits[0])
	}

	// Legacy exact resource_type remains backward compatible.
	legacy := env.request(http.MethodGet, "/api/v1/audits?resource_type=repository", nil)
	if legacy.Code != http.StatusOK {
		t.Fatalf("legacy audits status = %d: %s", legacy.Code, legacy.Body.String())
	}
	var legacyBody auditListResponse
	decodeBody(t, legacy, &legacyBody)
	if legacyBody.Total != 1 || len(legacyBody.Audits) != 1 ||
		legacyBody.Audits[0].Action != "repo.create" {
		t.Fatalf("legacy audits body = %+v", legacyBody)
	}

	// Combined legacy + multi-type parameters use the union of types.
	union := env.request(http.MethodGet, "/api/v1/audits?resource_type=repository&resource_types=repo_token&limit=10", nil)
	if union.Code != http.StatusOK {
		t.Fatalf("union audits status = %d: %s", union.Code, union.Body.String())
	}
	var unionBody auditListResponse
	decodeBody(t, union, &unionBody)
	if unionBody.Total != 3 || len(unionBody.Audits) != 3 {
		t.Fatalf("union audits body = %+v, want 3 rows", unionBody)
	}

	// Auth & Settings group covers owner_api_token and app_setting, preserving
	// real poll/system trigger values.
	auth := env.request(http.MethodGet, "/api/v1/audits?resource_types=owner_account,owner_api_token,app_setting,settings,notification", nil)
	if auth.Code != http.StatusOK {
		t.Fatalf("auth group status = %d: %s", auth.Code, auth.Body.String())
	}
	var authBody auditListResponse
	decodeBody(t, auth, &authBody)
	if authBody.Total != 2 || len(authBody.Audits) != 2 {
		t.Fatalf("auth group body = %+v, want 2 rows", authBody)
	}
	triggers := map[string]string{}
	for _, entry := range authBody.Audits {
		triggers[entry.ResourceType] = entry.Trigger
	}
	if triggers["app_setting"] != store.AuditTriggerPoll || triggers["owner_api_token"] != store.AuditTriggerManual {
		t.Fatalf("auth group triggers = %+v", triggers)
	}

	// Keyword search matches case-insensitively across action, error message,
	// detail JSON and actor, with service-side total + pagination.
	search := env.request(http.MethodGet, "/api/v1/audits?q=ROTATION&limit=1&offset=0", nil)
	if search.Code != http.StatusOK {
		t.Fatalf("search status = %d: %s", search.Code, search.Body.String())
	}
	var searchBody auditListResponse
	decodeBody(t, search, &searchBody)
	if searchBody.Total != 1 || len(searchBody.Audits) != 1 || searchBody.Audits[0].Action != "token.revoke" {
		t.Fatalf("search body = %+v, want token.revoke via error_msg", searchBody)
	}
	detailSearch := env.request(http.MethodGet, "/api/v1/audits?q=detail-marker", nil)
	var detailBody auditListResponse
	decodeBody(t, detailSearch, &detailBody)
	if detailBody.Total != 1 || len(detailBody.Audits) != 1 || detailBody.Audits[0].Action != "token.revoke" {
		t.Fatalf("detail search body = %+v", detailBody)
	}
	combined := env.request(http.MethodGet, "/api/v1/audits?resource_types=repository,repo_token&q=TOKEN&limit=1&offset=1", nil)
	if combined.Code != http.StatusOK {
		t.Fatalf("combined status = %d: %s", combined.Code, combined.Body.String())
	}
	var combinedBody auditListResponse
	decodeBody(t, combined, &combinedBody)
	if combinedBody.Total != 2 || len(combinedBody.Audits) != 1 {
		t.Fatalf("combined body = %+v, want total 2 len 1", combinedBody)
	}

	// resource_types accepts up to 32 entries of at most 64 chars each.
	maxTypes := make([]string, maxAuditResourceTypes)
	for i := range maxTypes {
		maxTypes[i] = "type_" + string(rune('a'+i%26)) + "_" + strings.Repeat("x", 5)
	}
	okMax := env.request(http.MethodGet, "/api/v1/audits?resource_types="+url.QueryEscape(strings.Join(maxTypes, ",")), nil)
	if okMax.Code != http.StatusOK {
		t.Fatalf("max resource_types status = %d: %s", okMax.Code, okMax.Body.String())
	}
	maxLengthType := strings.Repeat("z", maxAuditResourceTypeLength)
	okLength := env.request(http.MethodGet, "/api/v1/audits?resource_types="+url.QueryEscape(maxLengthType), nil)
	if okLength.Code != http.StatusOK {
		t.Fatalf("max-length resource type status = %d: %s", okLength.Code, okLength.Body.String())
	}
	tooMany := append(append([]string{}, maxTypes...), "extra")
	for _, test := range []struct {
		name  string
		query string
	}{
		{"too many types", "resource_types=" + url.QueryEscape(strings.Join(tooMany, ","))},
		{"entry too long", "resource_types=" + url.QueryEscape(strings.Repeat("q", maxAuditResourceTypeLength+1))},
	} {
		rec := env.request(http.MethodGet, "/api/v1/audits?"+test.query, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400: %s", test.name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "resource_types") {
			t.Fatalf("%s body = %s, want resource_types detail", test.name, rec.Body.String())
		}
	}
}

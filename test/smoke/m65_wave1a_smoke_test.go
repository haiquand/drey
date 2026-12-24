//go:build smoke

package smoke

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type m65AgentDetail struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	BoundSources []struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		PathCount    int      `json:"path_count"`
		MissingPaths []string `json:"missing_paths"`
	} `json:"bound_sources"`
	BoundBackups []struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		LastStatus string `json:"last_status"`
	} `json:"bound_backups"`
}

type m65State struct {
	RunsLast24h struct {
		Total     int `json:"total"`
		Succeeded int `json:"succeeded"`
		Warnings  int `json:"warnings"`
		Failed    int `json:"failed"`
	} `json:"runs_last_24h"`
	NextScheduledRun *struct {
		BackupID   string `json:"backup_id"`
		BackupName string `json:"backup_name"`
		NextRunAt  string `json:"next_run_at"`
	} `json:"next_scheduled_run"`
}

type m65AuditList struct {
	Audits []map[string]any `json:"audits"`
	Total  int              `json:"total"`
}

type m65ActivityList struct {
	Items    []m65ActivityItem `json:"items"`
	Total    int               `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

type m65ActivityItem struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Status     string   `json:"status"`
	Operation  string   `json:"operation"`
	TargetType string   `json:"target_type"`
	TargetName string   `json:"target_name"`
	HasLog     bool     `json:"has_log"`
	Cancelable bool     `json:"cancelable"`
	Steps      []string `json:"step_operations"`
}

func TestM65Wave1ASmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)

	repo := createSmokeRepo(t, server, "m65-wave1a-repo")
	agent, _ := createSmokeAgent(t, server, "m65-wave1a-agent")

	sourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "m65-wave1a-source", "paths": []string{"/remote/a", "/remote/b", "/remote/c"},
	})
	requireStatus(t, sourceRes, http.StatusCreated)
	var source source
	sourceRes.decode(t, &source)

	backupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name":      "m65-wave1a-backup",
		"repo_id":   repo.ID,
		"source_id": source.ID,
		"agent_id":  agent.ID,
		"schedule": map[string]any{
			"enabled": true, "cron_expr": "0 2 * * *", "timezone": "UTC", "overlap_policy": "skip",
		},
	})
	requireStatus(t, backupRes, http.StatusCreated)
	var backupRecord backup
	backupRes.decode(t, &backupRecord)

	// Grants are locked to append_only: full returns 400.
	fullGrant := server.api(t, http.MethodPut,
		"/api/v1/agents/"+url.PathEscape(agent.ID)+"/grants/"+url.PathEscape(repo.ID),
		map[string]any{"permission": "full"})
	requireStatus(t, fullGrant, http.StatusBadRequest)
	requireStatus(t, server.api(t, http.MethodPut,
		"/api/v1/agents/"+url.PathEscape(agent.ID)+"/grants/"+url.PathEscape(repo.ID),
		map[string]any{}), http.StatusOK)

	// Agent detail exposes bound_sources (with path_count) and bound_backups.
	detailRes := server.api(t, http.MethodGet, "/api/v1/agents/"+url.PathEscape(agent.ID), nil)
	requireStatus(t, detailRes, http.StatusOK)
	var detail m65AgentDetail
	detailRes.decode(t, &detail)
	if len(detail.BoundSources) != 1 || detail.BoundSources[0].ID != source.ID ||
		detail.BoundSources[0].Name != "m65-wave1a-source" || detail.BoundSources[0].PathCount != 3 {
		t.Fatalf("agent bound_sources = %+v", detail.BoundSources)
	}
	if len(detail.BoundSources[0].MissingPaths) != 3 ||
		detail.BoundSources[0].MissingPaths[0] != "/remote/a" {
		t.Fatalf("agent bound_sources missing_paths = %+v, want all 3 remote paths", detail.BoundSources[0].MissingPaths)
	}
	if len(detail.BoundBackups) != 1 || detail.BoundBackups[0].ID != backupRecord.ID ||
		detail.BoundBackups[0].Name != "m65-wave1a-backup" || detail.BoundBackups[0].LastStatus == "" {
		t.Fatalf("agent bound_backups = %+v", detail.BoundBackups)
	}

	// Deleting a bound agent is rejected atomically with the reference names.
	deleteRes := server.api(t, http.MethodDelete, "/api/v1/agents/"+url.PathEscape(agent.ID), nil)
	requireStatus(t, deleteRes, http.StatusConflict)
	requireBodyContains(t, deleteRes, "m65-wave1a-source")
	requireBodyContains(t, deleteRes, "m65-wave1a-backup")

	// /state reports runs_last_24h and the scheduler's next backup trigger;
	// global pause nulls next_scheduled_run.
	stateRes := server.api(t, http.MethodGet, "/api/v1/state", nil)
	requireStatus(t, stateRes, http.StatusOK)
	var state m65State
	stateRes.decode(t, &state)
	if state.NextScheduledRun == nil || state.NextScheduledRun.BackupID != backupRecord.ID ||
		state.NextScheduledRun.BackupName != "m65-wave1a-backup" || state.NextScheduledRun.NextRunAt == "" {
		t.Fatalf("next_scheduled_run = %+v", state.NextScheduledRun)
	}
	requireStatus(t, server.api(t, http.MethodPost, "/api/v1/backups/pause-all", nil), http.StatusOK)
	stateRes = server.api(t, http.MethodGet, "/api/v1/state", nil)
	requireStatus(t, stateRes, http.StatusOK)
	state = m65State{}
	stateRes.decode(t, &state)
	if state.NextScheduledRun != nil {
		t.Fatalf("next_scheduled_run while paused = %+v, want null", state.NextScheduledRun)
	}
	requireStatus(t, server.api(t, http.MethodPost, "/api/v1/backups/resume-all", nil), http.StatusOK)

	// Run a repository check so the unified activity feed has a maintenance row.
	checkRes := server.api(t, http.MethodPost, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/check", map[string]any{})
	requireStatus(t, checkRes, http.StatusOK)
	var checked run
	checkRes.decode(t, &checked)
	if checked.ID == "" || checked.Operation != "check" {
		t.Fatalf("check run = %+v", checked)
	}
	activityRes := server.api(t, http.MethodGet, "/api/v1/activity/runs?kind=maintenance&page_size=10", nil)
	requireStatus(t, activityRes, http.StatusOK)
	var activity m65ActivityList
	activityRes.decode(t, &activity)
	if activity.Total < 1 || len(activity.Items) < 1 || activity.Page != 1 || activity.PageSize != 10 {
		t.Fatalf("activity runs = %+v", activity)
	}
	foundCheck := false
	for _, item := range activity.Items {
		if item.ID == checked.ID && item.Kind == "check" && item.Operation == "check" && item.HasLog {
			foundCheck = true
		}
	}
	if !foundCheck {
		t.Fatalf("activity runs missing check row with has_log: %+v", activity.Items)
	}
	requireStatus(t, server.api(t, http.MethodGet, "/api/v1/activity/runs?kind=bogus", nil), http.StatusBadRequest)
	requireStatus(t, server.api(t, http.MethodGet, "/api/v1/activity/runs?page_size=0", nil), http.StatusBadRequest)

	// /audits supports offset and returns filtered total.
	auditRes := server.api(t, http.MethodGet, "/api/v1/audits?limit=1&offset=1", nil)
	requireStatus(t, auditRes, http.StatusOK)
	var audits m65AuditList
	auditRes.decode(t, &audits)
	if audits.Total < 2 || len(audits.Audits) != 1 {
		t.Fatalf("audits page = total %d len %d, want total>=2 len 1", audits.Total, len(audits.Audits))
	}
	multiAudit := server.api(t, http.MethodGet, "/api/v1/audits?resource_types=repository,backup&limit=1", nil)
	requireStatus(t, multiAudit, http.StatusOK)
	var multiAudits m65AuditList
	multiAudit.decode(t, &multiAudits)
	if multiAudits.Total < 1 || len(multiAudits.Audits) != 1 {
		t.Fatalf("multi-type audits = total %d len %d, want total>=1 len 1", multiAudits.Total, len(multiAudits.Audits))
	}
	searchAudit := server.api(t, http.MethodGet, "/api/v1/audits?q=m65-wave1a-repo&limit=1", nil)
	requireStatus(t, searchAudit, http.StatusOK)
	var searchAudits m65AuditList
	searchAudit.decode(t, &searchAudits)
	if searchAudits.Total < 1 || len(searchAudits.Audits) != 1 {
		t.Fatalf("keyword audits = total %d len %d, want total>=1 len 1", searchAudits.Total, len(searchAudits.Audits))
	}
	badAudit := server.api(t, http.MethodGet, "/api/v1/audits?offset=-1", nil)
	requireStatus(t, badAudit, http.StatusBadRequest)
	if !strings.Contains(string(badAudit.Body), "offset") {
		t.Fatalf("invalid offset body = %s", truncateBody(badAudit.Body))
	}
	tooManyTypes := make([]string, 33)
	for i := range tooManyTypes {
		tooManyTypes[i] = "type"
	}
	tooManyURL := "/api/v1/audits?resource_types=" + url.QueryEscape(strings.Join(tooManyTypes, ","))
	tooManyAudit := server.api(t, http.MethodGet, tooManyURL, nil)
	requireStatus(t, tooManyAudit, http.StatusBadRequest)
	requireBodyContains(t, tooManyAudit, "resource_types")
	longTypeURL := "/api/v1/audits?resource_types=" + url.QueryEscape(strings.Repeat("a", 65))
	longTypeAudit := server.api(t, http.MethodGet, longTypeURL, nil)
	requireStatus(t, longTypeAudit, http.StatusBadRequest)
	requireBodyContains(t, longTypeAudit, "resource_types")
}

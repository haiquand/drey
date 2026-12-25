//go:build smoke

package smoke

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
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

	// #5: unlock persists an operation=unlock run, its log, and appears under
	// activity maintenance.
	unlockRes := server.api(t, http.MethodPost, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/unlock", map[string]any{})
	requireStatus(t, unlockRes, http.StatusOK)
	var unlockBody struct {
		Status   string `json:"status"`
		ExitCode int    `json:"exit_code"`
		Output   string `json:"output"`
	}
	unlockRes.decode(t, &unlockBody)
	if unlockBody.Status != "completed" || unlockBody.ExitCode != 0 {
		t.Fatalf("unlock response = %+v", unlockBody)
	}
	repoRunsRes := server.api(t, http.MethodGet, "/api/v1/runs?repo_id="+url.PathEscape(repo.ID), nil)
	requireStatus(t, repoRunsRes, http.StatusOK)
	var repoRunsList struct {
		Runs []run `json:"runs"`
	}
	repoRunsRes.decode(t, &repoRunsList)
	var unlockRunID string
	for _, r := range repoRunsList.Runs {
		if r.Operation == "unlock" {
			unlockRunID = r.ID
			break
		}
	}
	if unlockRunID == "" {
		t.Fatalf("repo runs missing unlock row: %+v", repoRunsList.Runs)
	}
	unlockLogRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(unlockRunID)+"/log", nil)
	requireStatus(t, unlockLogRes, http.StatusOK)
	var unlockLog struct {
		RunID     string `json:"run_id"`
		Content   string `json:"content"`
		Available bool   `json:"available"`
	}
	unlockLogRes.decode(t, &unlockLog)
	if !unlockLog.Available || unlockLog.RunID != unlockRunID || strings.TrimSpace(unlockLog.Content) == "" {
		t.Fatalf("unlock run log = %+v", unlockLog)
	}
	unlockActivityRes := server.api(t, http.MethodGet, "/api/v1/activity/runs?kind=maintenance&page_size=20", nil)
	requireStatus(t, unlockActivityRes, http.StatusOK)
	var unlockActivity m65ActivityList
	unlockActivityRes.decode(t, &unlockActivity)
	foundUnlock := false
	for _, item := range unlockActivity.Items {
		if item.ID == unlockRunID && item.Kind == "unlock" && item.Operation == "unlock" && item.HasLog {
			foundUnlock = true
		}
	}
	if !foundUnlock {
		t.Fatalf("activity maintenance missing unlock row %s: %+v", unlockRunID, unlockActivity.Items)
	}

	// #14: job.approve and job.reject record "<job_name> #<run_number>" as
	// resource_name and preserve detail.decision.
	approvalJobRes := server.api(t, http.MethodPost, "/api/v1/jobs", map[string]any{
		"name": "smoke-approval-audit",
		"mode": "graph",
		"definition": map[string]any{
			"steps": []any{
				map[string]any{
					"id":     "gate",
					"action": "approval",
					"params": map[string]any{"message": "confirm", "timeout": "5m"},
				},
			},
		},
	})
	requireStatus(t, approvalJobRes, http.StatusCreated)
	var approvalJob job
	approvalJobRes.decode(t, &approvalJob)
	runApprovalCase := func(decisionPath, actorKey, actor, expectedAction, expectedDecision string) {
		t.Helper()
		triggerRes := server.api(t, http.MethodPost, "/api/v1/jobs/"+url.PathEscape(approvalJob.ID)+"/run", map[string]any{})
		requireStatus(t, triggerRes, http.StatusAccepted)
		var triggered struct {
			JobRunID string `json:"job_run_id"`
		}
		triggerRes.decode(t, &triggered)
		var runNumber int
		deadline := time.Now().Add(asyncTimeout)
		for {
			jrRes := server.api(t, http.MethodGet, "/api/v1/job-runs/"+url.PathEscape(triggered.JobRunID), nil)
			if jrRes.Status == http.StatusOK {
				var jr struct {
					RunNumber int `json:"run_number"`
					Steps     []struct {
						StepID string `json:"step_id"`
						Status string `json:"status"`
					} `json:"steps"`
				}
				jrRes.decode(t, &jr)
				runNumber = jr.RunNumber
				waiting := false
				for _, st := range jr.Steps {
					if st.StepID == "gate" && st.Status == "waiting_approval" {
						waiting = true
						break
					}
				}
				if waiting {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("job run %s step gate did not reach waiting_approval within %s", triggered.JobRunID, asyncTimeout)
			}
			time.Sleep(pollInterval)
		}
		payload := map[string]any{actorKey: actor}
		if expectedDecision == "rejected" {
			payload["reason"] = "smoke verify"
		}
		decRes := server.api(t, http.MethodPost,
			"/api/v1/job-runs/"+url.PathEscape(triggered.JobRunID)+"/steps/gate/"+decisionPath, payload)
		requireStatus(t, decRes, http.StatusAccepted)
		auditQRes := server.api(t, http.MethodGet,
			"/api/v1/audits?action="+url.QueryEscape(expectedAction)+"&limit=20", nil)
		requireStatus(t, auditQRes, http.StatusOK)
		var auditPage m65AuditList
		auditQRes.decode(t, &auditPage)
		wantName := fmt.Sprintf("smoke-approval-audit #%d", runNumber)
		found := false
		for _, a := range auditPage.Audits {
			if a["resource_id"] == triggered.JobRunID {
				if a["resource_name"] != wantName {
					t.Fatalf("%s audit resource_name = %v, want %q", expectedAction, a["resource_name"], wantName)
				}
				detail, _ := a["detail"].(map[string]any)
				if detail["decision"] != expectedDecision {
					t.Fatalf("%s audit detail = %+v, want decision=%q", expectedAction, detail, expectedDecision)
				}
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing %s audit for job run %s: %+v", expectedAction, triggered.JobRunID, auditPage.Audits)
		}
	}
	runApprovalCase("approve", "approved_by", "alice", "job.approve", "approved")
	runApprovalCase("reject", "rejected_by", "bob", "job.reject", "rejected")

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

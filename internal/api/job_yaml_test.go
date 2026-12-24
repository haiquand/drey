package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

func TestJobYAMLImportAndRenderRoundTrip(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("repo", "/data/repo", "secret")
	backup := env.createBackupViaStore("photos-daily", repo, "/data/photos")
	hook, err := env.store.CreateHook(ctx, store.CreateHookParams{
		Name:    "alert-hook",
		Type:    store.HookTypeHTTP,
		Config:  map[string]any{"url": "https://example.test/hook"},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateHook() error = %v", err)
	}

	const document = `version: 1
name: nightly-photos
on:
  cron: "0 3 * * *"
  timezone: Asia/Shanghai
  overlap: skip
hooks:
  on_success: [alert-hook]
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
    timeout: 2h
    retry:
      limit: 2
      interval: 30s
    continue_on: failure
`
	rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", map[string]any{"yaml": document})
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d: %s", rec.Code, rec.Body.String())
	}
	var created jobResponse
	decodeBody(t, rec, &created)
	if created.Name != "nightly-photos" || created.Mode != "graph" || created.ID == "" {
		t.Fatalf("created = %+v", created)
	}
	if created.Schedule == nil || created.Schedule.CronExpr != "0 3 * * *" ||
		created.Schedule.Timezone != "Asia/Shanghai" || created.Schedule.OverlapPolicy != "skip" {
		t.Fatalf("created schedule = %+v", created.Schedule)
	}
	if got := hookIDsFor(created.Hooks, "on_success"); len(got) != 1 || got[0] != hook.ID {
		t.Fatalf("created hooks = %v, want on_success [%s]", created.Hooks, hook.ID)
	}
	steps, _ := created.Definition["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("created definition steps = %v", created.Definition)
	}
	step, _ := steps[0].(map[string]any)
	params, _ := step["params"].(map[string]any)
	if params["backup_id"] != backup.ID {
		t.Fatalf("created step params = %v, want backup_id %s", params, backup.ID)
	}

	rec = env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get yaml status = %d: %s", rec.Code, rec.Body.String())
	}
	var preview jobYAMLResponse
	decodeBody(t, rec, &preview)
	formattedBytes, err := job.FormatYAML(document)
	if err != nil {
		t.Fatalf("FormatYAML() error = %v", err)
	}
	formatted := string(formattedBytes)
	if preview.YAML != formatted {
		t.Fatalf("GET yaml mismatch:\n--- got ---\n%s\n--- want ---\n%s", preview.YAML, formatted)
	}

	// Renaming the referenced backup and hook must show up in subsequent renders.
	newBackupName := "photos-renamed"
	if _, err := env.store.UpdateBackup(ctx, backup.ID, store.UpdateBackupParams{Name: &newBackupName}); err != nil {
		t.Fatalf("UpdateBackup() error = %v", err)
	}
	newHookName := "alert-renamed"
	if _, err := env.store.UpdateHook(ctx, hook.ID, store.UpdateHookParams{Name: &newHookName}); err != nil {
		t.Fatalf("UpdateHook() error = %v", err)
	}
	rec = env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get yaml after rename status = %d: %s", rec.Code, rec.Body.String())
	}
	decodeBody(t, rec, &preview)
	if !strings.Contains(preview.YAML, "backup_name: photos-renamed") ||
		!strings.Contains(preview.YAML, "on_success: [alert-renamed]") {
		t.Fatalf("GET yaml did not resolve renamed objects live:\n%s", preview.YAML)
	}
	if strings.Contains(preview.YAML, "photos-daily") || strings.Contains(preview.YAML, "alert-hook") {
		t.Fatalf("GET yaml leaked stale names:\n%s", preview.YAML)
	}
}

func TestJobYAMLImportValidationErrors(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("repo", "/data/repo", "secret")
	env.createBackupViaStore("photos-daily", repo, "/data/photos")

	cases := map[string]struct {
		body map[string]any
		want int
	}{
		"missing yaml":      {map[string]any{}, http.StatusUnprocessableEntity},
		"unknown action":    {map[string]any{"yaml": "version: 1\nname: bad\nsteps:\n  - id: a\n    uses: sh\n    with:\n      cmd: echo hi\n"}, http.StatusBadRequest},
		"unknown field":     {map[string]any{"yaml": "version: 1\nname: bad\nmode: graph\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n"}, http.StatusBadRequest},
		"invalid cron":      {map[string]any{"yaml": "version: 1\nname: bad\non:\n  cron: nope\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n"}, http.StatusBadRequest},
		"invalid timezone":  {map[string]any{"yaml": "version: 1\nname: bad\non:\n  cron: \"0 3 * * *\"\n  timezone: Mars/Base\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n"}, http.StatusBadRequest},
		"unknown backup":    {map[string]any{"yaml": "version: 1\nname: bad\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: missing\n"}, http.StatusBadRequest},
		"unknown hook":      {map[string]any{"yaml": "version: 1\nname: bad\nhooks:\n  on_success: [missing]\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n"}, http.StatusBadRequest},
		"cycle":             {map[string]any{"yaml": "version: 1\nname: bad\nsteps:\n  - id: a\n    uses: backup\n    needs: [b]\n    with:\n      backup_name: photos-daily\n  - id: b\n    uses: backup\n    needs: [a]\n    with:\n      backup_name: photos-daily\n"}, http.StatusBadRequest},
		"duplicate step id": {map[string]any{"yaml": "version: 1\nname: bad\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n"}, http.StatusBadRequest},
		"invalid version":   {map[string]any{"yaml": "version: 2\nname: bad\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n"}, http.StatusBadRequest},
		"invalid retry":     {map[string]any{"yaml": "version: 1\nname: bad\nsteps:\n  - id: a\n    uses: backup\n    retry:\n      limit: -1\n    with:\n      backup_name: photos-daily\n"}, http.StatusBadRequest},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", test.body)
			if rec.Code != test.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, test.want, rec.Body.String())
			}
		})
	}

	// Duplicate job name surfaces as 409 conflict through the store.
	valid := map[string]any{"yaml": "version: 1\nname: duplicate-job\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n"}
	if rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", valid); rec.Code != http.StatusCreated {
		t.Fatalf("first import status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", valid); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate import status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodGet, "/api/v1/jobs/missing/yaml", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing job yaml status = %d, want 404", rec.Code)
	}
	_ = ctx
}

func TestJobYAMLImportResolvesExplicitBackupID(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("repo", "/data/repo", "secret")
	backup := env.createBackupViaStore("by-id", repo, "/data/photos")
	document := "version: 1\nname: id-fallback\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_id: " + backup.ID + "\n"
	rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", map[string]any{"yaml": document})
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d: %s", rec.Code, rec.Body.String())
	}
	var created jobResponse
	decodeBody(t, rec, &created)
	rec = env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get yaml status = %d: %s", rec.Code, rec.Body.String())
	}
	var preview jobYAMLResponse
	decodeBody(t, rec, &preview)
	if !strings.Contains(preview.YAML, "backup_name: by-id") {
		t.Fatalf("GET yaml did not render current backup_name:\n%s", preview.YAML)
	}
}

func TestJobYAMLImportPreservesExplicitDAGNeeds(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("repo", "/data/repo", "secret")
	env.createBackupViaStore("docs-daily", repo, "/data/docs")
	env.createBackupViaStore("photos-daily", repo, "/data/photos")
	const document = `version: 1
name: explicit-dag
steps:
  - id: backup_docs
    uses: backup
    needs: []
    with:
      backup_name: docs-daily
  - id: backup_photos
    uses: backup
    needs: []
    with:
      backup_name: photos-daily
  - id: backup_summary
    uses: backup
    needs: [backup_docs, backup_photos]
    with:
      backup_name: docs-daily
`
	rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", map[string]any{"yaml": document})
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d: %s", rec.Code, rec.Body.String())
	}
	var created jobResponse
	decodeBody(t, rec, &created)
	rec = env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get yaml status = %d: %s", rec.Code, rec.Body.String())
	}
	var preview jobYAMLResponse
	decodeBody(t, rec, &preview)
	if preview.YAML != document {
		t.Fatalf("explicit DAG round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", preview.YAML, document)
	}
}

func TestJobYAMLImportCanonicalizesOnDefaults(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("repo", "/data/repo", "secret")
	env.createBackupViaStore("photos-daily", repo, "/data/photos")
	tests := map[string]struct {
		document  string
		canonical string
	}{
		"only cron": {
			document: `version: 1
name: cron-only-api
on:
  cron: "0 3 * * *"
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
`,
			canonical: `version: 1
name: cron-only-api
on:
  cron: "0 3 * * *"
  timezone: UTC
  overlap: skip
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
`,
		},
		"cron and timezone": {
			document: `version: 1
name: timezone-only-api
on:
  cron: "30 2 * * 1"
  timezone: Europe/Berlin
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
`,
			canonical: `version: 1
name: timezone-only-api
on:
  cron: "30 2 * * 1"
  timezone: Europe/Berlin
  overlap: skip
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", map[string]any{"yaml": test.document})
			if rec.Code != http.StatusCreated {
				t.Fatalf("import status = %d: %s", rec.Code, rec.Body.String())
			}
			var created jobResponse
			decodeBody(t, rec, &created)
			rec = env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("get yaml status = %d: %s", rec.Code, rec.Body.String())
			}
			var preview jobYAMLResponse
			decodeBody(t, rec, &preview)
			if preview.YAML != test.canonical {
				t.Fatalf("on defaults round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", preview.YAML, test.canonical)
			}
		})
	}
}

func TestJobYAMLUpdateAndFormatAllActionsRoundTrip(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("repo-daily", "/data/repo", "secret")
	backup := env.createBackupViaStore("photos-daily", repo, "/data/photos")
	hook, err := env.store.CreateHook(ctx, store.CreateHookParams{
		Name:    "alert-hook",
		Type:    store.HookTypeHTTP,
		Config:  map[string]any{"url": "https://example.test/hook"},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateHook() error = %v", err)
	}

	const initial = `version: 1
name: initial-job
on:
  cron: "0 3 * * *"
  timezone: UTC
  overlap: skip
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
`
	rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", map[string]any{"yaml": initial})
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d: %s", rec.Code, rec.Body.String())
	}
	var created jobResponse
	decodeBody(t, rec, &created)

	const updatedDocument = `version: 1
name: all-actions-api
on:
  cron: "30 2 * * *"
  timezone: Asia/Shanghai
  overlap: queue
hooks:
  on_success: [alert-hook]
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
  - id: approve
    uses: approval
    with:
      timeout: 30m
      message: Continue cleanup
  - id: verify
    uses: check
    with:
      repo_name: repo-daily
      read_data_subset: 1/5
  - id: prune
    uses: forget
    with:
      repo_name: repo-daily
      keep_daily: 7
      keep_last: 5
      keep_monthly: 6
      keep_weekly: 4
      prune: true
`
	rec = env.request(http.MethodPut, "/api/v1/jobs/"+created.ID+"/yaml", map[string]any{"yaml": updatedDocument})
	if rec.Code != http.StatusOK {
		t.Fatalf("update yaml status = %d: %s", rec.Code, rec.Body.String())
	}
	var updated jobResponse
	decodeBody(t, rec, &updated)
	if updated.ID != created.ID || updated.Name != "all-actions-api" || updated.Mode != "graph" {
		t.Fatalf("updated job = %+v", updated)
	}
	if updated.Schedule == nil || updated.Schedule.CronExpr != "30 2 * * *" ||
		updated.Schedule.Timezone != "Asia/Shanghai" || updated.Schedule.OverlapPolicy != "queue" ||
		!updated.Schedule.Enabled {
		t.Fatalf("updated schedule = %+v", updated.Schedule)
	}
	if got := hookIDsFor(updated.Hooks, "on_success"); len(got) != 1 || got[0] != hook.ID {
		t.Fatalf("updated hooks = %v, want on_success [%s]", updated.Hooks, hook.ID)
	}
	steps, _ := updated.Definition["steps"].([]any)
	if len(steps) != 4 {
		t.Fatalf("updated steps = %v", updated.Definition)
	}
	approvalStep, _ := steps[1].(map[string]any)
	if approvalStep["approval_timeout_sec"] != float64(1800) {
		t.Fatalf("approval step = %v, want approval_timeout_sec 1800", approvalStep)
	}
	approvalParams, _ := approvalStep["params"].(map[string]any)
	if approvalParams["message"] != "Continue cleanup" || approvalParams["timeout"] != "30m" {
		t.Fatalf("approval params = %v", approvalParams)
	}
	checkStep, _ := steps[2].(map[string]any)
	checkParams, _ := checkStep["params"].(map[string]any)
	if checkParams["repo_id"] != repo.ID || checkParams["read_data_subset"] != "1/5" {
		t.Fatalf("check params = %v", checkParams)
	}
	forgetStep, _ := steps[3].(map[string]any)
	forgetParams, _ := forgetStep["params"].(map[string]any)
	if forgetParams["repo_id"] != repo.ID || forgetParams["keep_last"] != float64(5) ||
		forgetParams["keep_daily"] != float64(7) || forgetParams["keep_weekly"] != float64(4) ||
		forgetParams["keep_monthly"] != float64(6) || forgetParams["prune"] != true {
		t.Fatalf("forget params = %v", forgetParams)
	}
	if backup.ID == "" {
		t.Fatal("backup id missing")
	}

	rec = env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get yaml status = %d: %s", rec.Code, rec.Body.String())
	}
	var preview jobYAMLResponse
	decodeBody(t, rec, &preview)
	if preview.YAML != updatedDocument {
		t.Fatalf("GET yaml mismatch:\n--- got ---\n%s\n--- want ---\n%s", preview.YAML, updatedDocument)
	}

	// Format endpoint validates and canonicalizes offline without DB lookups.
	rec = env.request(http.MethodPost, "/api/v1/jobs/format-yaml", map[string]any{"yaml": updatedDocument})
	if rec.Code != http.StatusOK {
		t.Fatalf("format yaml status = %d: %s", rec.Code, rec.Body.String())
	}
	var formatted jobYAMLResponse
	decodeBody(t, rec, &formatted)
	if formatted.YAML != updatedDocument {
		t.Fatalf("format yaml mismatch:\n--- got ---\n%s\n--- want ---\n%s", formatted.YAML, updatedDocument)
	}
	rec = env.request(http.MethodPost, "/api/v1/jobs/format-yaml", map[string]any{
		"yaml": "version: 1\nname: bad\nsteps:\n  - id: a\n    uses: approval\n    with:\n      timeout: 500ms\n",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("format invalid status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	rec = env.request(http.MethodPost, "/api/v1/jobs/format-yaml", map[string]any{"yaml": "  "})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("format blank status = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// Live reverse resolution after renaming the referenced repository.
	newRepoName := "repo-renamed"
	if _, err := env.store.UpdateRepository(ctx, repo.ID, store.UpdateRepositoryParams{Name: &newRepoName}); err != nil {
		t.Fatalf("UpdateRepository() error = %v", err)
	}
	rec = env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get yaml after rename status = %d: %s", rec.Code, rec.Body.String())
	}
	decodeBody(t, rec, &preview)
	if !strings.Contains(preview.YAML, "repo_name: repo-renamed") || strings.Contains(preview.YAML, "repo_name: repo-daily") {
		t.Fatalf("GET yaml did not resolve renamed repository live:\n%s", preview.YAML)
	}

	// Removing the on section clears the embedded schedule.
	const noSchedule = `version: 1
name: all-actions-api
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
`
	rec = env.request(http.MethodPut, "/api/v1/jobs/"+created.ID+"/yaml", map[string]any{"yaml": noSchedule})
	if rec.Code != http.StatusOK {
		t.Fatalf("update without schedule status = %d: %s", rec.Code, rec.Body.String())
	}
	var cleared jobResponse
	decodeBody(t, rec, &cleared)
	if cleared.Schedule != nil {
		t.Fatalf("cleared schedule = %+v, want nil", cleared.Schedule)
	}

	// Invalid updates, unknown references, missing jobs and name conflicts.
	cases := map[string]struct {
		id   string
		body map[string]any
		want int
	}{
		"invalid yaml":       {created.ID, map[string]any{"yaml": "version: 2\nname: bad\n"}, http.StatusBadRequest},
		"blank yaml":         {created.ID, map[string]any{"yaml": "  "}, http.StatusBadRequest},
		"unknown repository": {created.ID, map[string]any{"yaml": "version: 1\nname: bad\nsteps:\n  - id: a\n    uses: check\n    with:\n      repo_name: missing\n"}, http.StatusBadRequest},
		"missing job":        {"missing", map[string]any{"yaml": noSchedule}, http.StatusNotFound},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPut, "/api/v1/jobs/"+test.id+"/yaml", test.body)
			if rec.Code != test.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, test.want, rec.Body.String())
			}
		})
	}

	conflict := "version: 1\nname: taken-name\nsteps:\n  - id: a\n    uses: backup\n    with:\n      backup_name: photos-daily\n"
	if rec := env.request(http.MethodPost, "/api/v1/jobs/import-yaml", map[string]any{"yaml": conflict}); rec.Code != http.StatusCreated {
		t.Fatalf("import conflict fixture status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = env.request(http.MethodPut, "/api/v1/jobs/"+created.ID+"/yaml", map[string]any{"yaml": conflict})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name update status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

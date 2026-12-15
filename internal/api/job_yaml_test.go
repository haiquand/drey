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

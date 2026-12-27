package job_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core/job"
)

type fakeResolver struct {
	backupsByName map[string]string
	backupsByID   map[string]string
	hooksByName   map[string]string
	hooksByID     map[string]string
	reposByName   map[string]string
	reposByID     map[string]string
}

func newFakeResolver() *fakeResolver {
	return &fakeResolver{
		backupsByName: make(map[string]string),
		backupsByID:   make(map[string]string),
		hooksByName:   make(map[string]string),
		hooksByID:     make(map[string]string),
		reposByName:   make(map[string]string),
		reposByID:     make(map[string]string),
	}
}

func (r *fakeResolver) addBackup(name, id string) {
	r.backupsByName[name] = id
	r.backupsByID[id] = name
}

func (r *fakeResolver) addHook(name, id string) {
	r.hooksByName[name] = id
	r.hooksByID[id] = name
}

func (r *fakeResolver) addRepo(name, id string) {
	r.reposByName[name] = id
	r.reposByID[id] = name
}

func (r *fakeResolver) renameBackup(id, newName string) {
	if old, ok := r.backupsByID[id]; ok {
		delete(r.backupsByName, old)
	}
	r.backupsByID[id] = newName
	r.backupsByName[newName] = id
}

func (r *fakeResolver) renameHook(id, newName string) {
	if old, ok := r.hooksByID[id]; ok {
		delete(r.hooksByName, old)
	}
	r.hooksByID[id] = newName
	r.hooksByName[newName] = id
}

func (r *fakeResolver) renameRepo(id, newName string) {
	if old, ok := r.reposByID[id]; ok {
		delete(r.reposByName, old)
	}
	r.reposByID[id] = newName
	r.reposByName[newName] = id
}

func (r *fakeResolver) ResolveBackupByName(_ context.Context, name string) (string, error) {
	id, ok := r.backupsByName[name]
	if !ok {
		return "", errors.New("backup not found")
	}
	return id, nil
}

func (r *fakeResolver) ResolveHookByName(_ context.Context, name string) (string, error) {
	id, ok := r.hooksByName[name]
	if !ok {
		return "", errors.New("hook not found")
	}
	return id, nil
}

func (r *fakeResolver) ResolveBackupNameByID(_ context.Context, id string) (string, error) {
	name, ok := r.backupsByID[id]
	if !ok {
		return "", errors.New("backup not found")
	}
	return name, nil
}

func (r *fakeResolver) ResolveHookNameByID(_ context.Context, id string) (string, error) {
	name, ok := r.hooksByID[id]
	if !ok {
		return "", errors.New("hook not found")
	}
	return name, nil
}

func (r *fakeResolver) ResolveRepoByName(_ context.Context, name string) (string, error) {
	id, ok := r.reposByName[name]
	if !ok {
		return "", errors.New("repository not found")
	}
	return id, nil
}

func (r *fakeResolver) ResolveRepoNameByID(_ context.Context, id string) (string, error) {
	name, ok := r.reposByID[id]
	if !ok {
		return "", errors.New("repository not found")
	}
	return name, nil
}

// simulateDB round-trips the compiled job through the JSON representation used
// by the jobs table, mirroring YAML -> DB -> YAML without opening SQLite.
func simulateDB(t *testing.T, compiled *job.CompiledJob) *job.CompiledJob {
	t.Helper()
	definitionJSON, err := json.Marshal(compiled.DefinitionMap())
	if err != nil {
		t.Fatalf("marshal definition: %v", err)
	}
	definition, err := job.ParseDefinition(definitionJSON)
	if err != nil {
		t.Fatalf("parse definition: %v", err)
	}
	hooksJSON, err := json.Marshal(compiled.HooksMap())
	if err != nil {
		t.Fatalf("marshal hooks: %v", err)
	}
	var hooksMap map[string]any
	if err := json.Unmarshal(hooksJSON, &hooksMap); err != nil {
		t.Fatalf("unmarshal hooks: %v", err)
	}
	reconstructed, err := job.NewCompiledJobFromDefinition(compiled.Name, definition)
	if err != nil {
		t.Fatalf("NewCompiledJobFromDefinition() error = %v", err)
	}
	reconstructed.On = compiled.On
	reconstructed.Hooks = job.HookListsFromMap(hooksMap)
	return reconstructed
}

func TestYAMLRoundTripLinearOmittedNeeds(t *testing.T) {
	const canonical = `version: 1
name: nightly-photos
on:
  cron: "0 3 * * *"
  timezone: Asia/Shanghai
  overlap: skip
hooks:
  on_start: [uptime-kuma]
  on_success: [uptime-kuma]
  on_failure: [alert-webhook]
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
	resolver := newFakeResolver()
	resolver.addBackup("photos-daily", "bkp-photos")
	resolver.addHook("uptime-kuma", "hook-uptime")
	resolver.addHook("alert-webhook", "hook-alert")

	compiled, err := job.CompileYAML(context.Background(), canonical, resolver)
	if err != nil {
		t.Fatalf("CompileYAML() error = %v", err)
	}
	if len(compiled.Steps) != 1 {
		t.Fatalf("steps = %d, want 1", len(compiled.Steps))
	}
	step := compiled.Steps[0]
	if got := step.Params["backup_id"]; got != "bkp-photos" {
		t.Fatalf("compiled backup_id = %v, want bkp-photos", got)
	}
	if got := compiled.Hooks.OnSuccess; len(got) != 1 || got[0] != "hook-uptime" {
		t.Fatalf("compiled hooks.on_success = %v, want [hook-uptime]", got)
	}
	if got := compiled.On; got == nil || got.Cron != "0 3 * * *" || got.Timezone != "Asia/Shanghai" || got.Overlap != "skip" {
		t.Fatalf("compiled on = %+v", got)
	}

	stored := simulateDB(t, compiled)
	rendered, err := job.RenderYAML(context.Background(), stored, resolver)
	if err != nil {
		t.Fatalf("RenderYAML() error = %v", err)
	}
	formatted, err := job.FormatYAML(rendered)
	if err != nil {
		t.Fatalf("FormatYAML() error = %v", err)
	}
	if string(formatted) != canonical {
		t.Fatalf("round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", formatted, canonical)
	}
	if string(rendered) != canonical {
		t.Fatalf("RenderYAML output is not canonical:\n--- got ---\n%s\n--- want ---\n%s", rendered, canonical)
	}
}

func TestYAMLRoundTripExplicitDAGNeeds(t *testing.T) {
	const canonical = `version: 1
name: multi-backup-pipeline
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
      backup_name: meta-archive
`
	resolver := newFakeResolver()
	resolver.addBackup("docs-daily", "bkp-docs")
	resolver.addBackup("photos-daily", "bkp-photos")
	resolver.addBackup("meta-archive", "bkp-meta")

	compiled, err := job.CompileYAML(context.Background(), canonical, resolver)
	if err != nil {
		t.Fatalf("CompileYAML() error = %v", err)
	}
	if got := compiled.Steps[1].Needs; len(got) != 0 {
		t.Fatalf("backup_photos needs = %v, want []", got)
	}
	if got := compiled.Steps[2].Needs; len(got) != 2 || got[0] != "backup_docs" || got[1] != "backup_photos" {
		t.Fatalf("backup_summary needs = %v, want [backup_docs backup_photos]", got)
	}

	stored := simulateDB(t, compiled)
	rendered, err := job.RenderYAML(context.Background(), stored, resolver)
	if err != nil {
		t.Fatalf("RenderYAML() error = %v", err)
	}
	formatted, err := job.FormatYAML(rendered)
	if err != nil {
		t.Fatalf("FormatYAML() error = %v", err)
	}
	if string(formatted) != canonical {
		t.Fatalf("round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", formatted, canonical)
	}
}

func TestYAMLRenderLiveReverseResolverAfterRename(t *testing.T) {
	const source = `version: 1
name: rename-check
hooks:
  on_success: [old-hook]
steps:
  - id: run
    uses: backup
    with:
      backup_name: old-backup
`
	resolver := newFakeResolver()
	resolver.addBackup("old-backup", "bkp-1")
	resolver.addHook("old-hook", "hook-1")

	compiled, err := job.CompileYAML(context.Background(), source, resolver)
	if err != nil {
		t.Fatalf("CompileYAML() error = %v", err)
	}
	stored := simulateDB(t, compiled)
	resolver.renameBackup("bkp-1", "new-backup")
	resolver.renameHook("hook-1", "new-hook")

	rendered, err := job.RenderYAML(context.Background(), stored, resolver)
	if err != nil {
		t.Fatalf("RenderYAML() error = %v", err)
	}
	text := string(rendered)
	if !strings.Contains(text, "backup_name: new-backup") || !strings.Contains(text, "on_success: [new-hook]") {
		t.Fatalf("RenderYAML did not live-resolve renamed objects:\n%s", text)
	}
	if strings.Contains(text, "old-backup") || strings.Contains(text, "old-hook") {
		t.Fatalf("RenderYAML leaked stale names:\n%s", text)
	}
}

func TestYAMLFormatIdempotent(t *testing.T) {
	source := `version: 1
name: fmt-check
steps:
  - id: first
    uses: backup
    with:
      backup_name: first-backup
  - id: second
    uses: backup
    needs: [first]
    with:
      backup_name: second-backup
`
	formatted, err := job.FormatYAML(source)
	if err != nil {
		t.Fatalf("FormatYAML() error = %v", err)
	}
	once, err := job.FormatYAML(formatted)
	if err != nil {
		t.Fatalf("FormatYAML(second pass) error = %v", err)
	}
	if string(formatted) != string(once) {
		t.Fatalf("FormatYAML is not idempotent:\n--- once ---\n%s\n--- twice ---\n%s", formatted, once)
	}
	if strings.Contains(string(formatted), "needs:") {
		t.Fatalf("FormatYAML should omit linearly-derived needs:\n%s", formatted)
	}
	explicitRoot, err := job.FormatYAML(`version: 1
name: explicit-root
steps:
  - id: first
    uses: backup
    needs: []
    with:
      backup_name: first-backup
`)
	if err != nil {
		t.Fatalf("FormatYAML(explicit root) error = %v", err)
	}
	if !strings.Contains(string(explicitRoot), "needs: []") {
		t.Fatalf("FormatYAML should preserve explicit parallel root needs:\n%s", explicitRoot)
	}
}

func TestYAMLActionRegistryAndBackupParams(t *testing.T) {
	registry := job.DefaultRegistry()
	names := registry.Names()
	wantNames := []string{"approval", "backup", "check", "copy", "forget", "http"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("default registry names = %v, want %v", names, wantNames)
	}
	if _, ok := registry.Get("check"); !ok {
		t.Fatal("check action missing from default registry")
	}
	spec, ok := registry.Get("backup")
	if !ok {
		t.Fatal("backup action missing")
	}
	if err := spec.ValidateParams(map[string]any{"backup_name": "photos"}); err != nil {
		t.Fatalf("ValidateParams(backup_name) error = %v", err)
	}
	if err := spec.ValidateParams(map[string]any{"backup_id": "id-1"}); err != nil {
		t.Fatalf("ValidateParams(backup_id) error = %v", err)
	}
	if err := spec.ValidateParams(map[string]any{"backup_name": "photos", "extra": true}); err == nil {
		t.Fatal("ValidateParams(unknown field) should fail")
	}
	if err := spec.ValidateParams(nil); err == nil {
		t.Fatal("ValidateParams(nil) should fail")
	}
	resolver := newFakeResolver()
	resolver.addBackup("photos", "bkp-1")
	resolved, err := spec.ResolveParams(context.Background(), map[string]any{"backup_name": "photos"}, resolver)
	if err != nil {
		t.Fatalf("ResolveParams() error = %v", err)
	}
	if resolved.Params["backup_id"] != "bkp-1" || resolved.With["backup_id"] != "bkp-1" {
		t.Fatalf("ResolveParams() = %+v", resolved)
	}
	rendered, err := spec.RenderParams(context.Background(), resolved, resolver)
	if err != nil {
		t.Fatalf("RenderParams() error = %v", err)
	}
	if rendered["backup_name"] != "photos" {
		t.Fatalf("RenderParams() = %v", rendered)
	}
}

func TestYAMLLintRejectsInvalidDocuments(t *testing.T) {
	validStep := `steps:
  - id: a
    uses: backup
    with:
      backup_name: backup-a
`
	tests := map[string]string{
		"unknown action sh": `version: 1
name: bad
steps:
  - id: a
    uses: sh
    with:
      script: echo hi
`,
		"unknown action restore": `version: 1
name: bad
steps:
  - id: a
    uses: restore
`,
		"cycle": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    needs: [b]
    with:
      backup_name: a
  - id: b
    uses: backup
    needs: [a]
    with:
      backup_name: b
`,
		"duplicate step id": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    with:
      backup_name: a
  - id: a
    uses: backup
    with:
      backup_name: b
`,
		"unknown top-level field": "version: 1\nname: bad\nmode: graph\n" + validStep,
		"unknown step field": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    run: echo hi
    with:
      backup_name: a
`,
		"unknown on field": `version: 1
name: bad
on:
  cron: "0 3 * * *"
  seconds: 5
` + validStep,
		"unknown hooks field": `version: 1
name: bad
hooks:
  on_cancel: [hook]
` + validStep,
		"unknown retry field": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    retry:
      limit: 1
      jitter: true
    with:
      backup_name: a
`,
		"unknown with field": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    with:
      backup_name: a
      extra: nope
`,
		"invalid version": "version: 2\nname: bad\n" + validStep,
		"invalid cron": `version: 1
name: bad
on:
  cron: "not a cron"
` + validStep,
		"invalid timezone": `version: 1
name: bad
on:
  cron: "0 3 * * *"
  timezone: Mars/Olympus
` + validStep,
		"invalid step id": `version: 1
name: bad
steps:
  - id: 1bad
    uses: backup
    with:
      backup_name: a
`,
		"unknown dependency": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    needs: [missing]
    with:
      backup_name: a
`,
		"missing backup param": `version: 1
name: bad
steps:
  - id: a
    uses: backup
`,
		"invalid timeout": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    timeout: forever
    with:
      backup_name: a
`,
		"subsecond timeout 500ms": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    timeout: 500ms
    with:
      backup_name: a
`,
		"subsecond timeout 1500ms": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    timeout: 1500ms
    with:
      backup_name: a
`,
		"subsecond retry interval 500ms": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    retry:
      limit: 1
      interval: 500ms
    with:
      backup_name: a
`,
		"subsecond retry interval 1500ms": `version: 1
name: bad
steps:
  - id: a
    uses: backup
    retry:
      limit: 1
      interval: 1500ms
    with:
      backup_name: a
`,
		"check missing repo": `version: 1
name: bad
steps:
  - id: a
    uses: check
`,
		"check unknown field": `version: 1
name: bad
steps:
  - id: a
    uses: check
    with:
      repo_name: repo
      extra: nope
`,
		"check empty repo_name": `version: 1
name: bad
steps:
  - id: a
    uses: check
    with:
      repo_name: "   "
`,
		"check non-string subset": `version: 1
name: bad
steps:
  - id: a
    uses: check
    with:
      repo_name: repo
      read_data_subset: 10
`,
		"check empty subset": `version: 1
name: bad
steps:
  - id: a
    uses: check
    with:
      repo_name: repo
      read_data_subset: "  "
`,
		"forget missing repo": `version: 1
name: bad
steps:
  - id: a
    uses: forget
    with:
      keep_last: 1
`,
		"forget negative keep_last": `version: 1
name: bad
steps:
  - id: a
    uses: forget
    with:
      repo_name: repo
      keep_last: -1
`,
		"forget non-int keep_daily": `version: 1
name: bad
steps:
  - id: a
    uses: forget
    with:
      repo_name: repo
      keep_daily: seven
`,
		"forget fractional keep_weekly": `version: 1
name: bad
steps:
  - id: a
    uses: forget
    with:
      repo_name: repo
      keep_weekly: 1.5
`,
		"forget non-bool prune": `version: 1
name: bad
steps:
  - id: a
    uses: forget
    with:
      repo_name: repo
      prune: "yes"
`,
		"forget unknown field": `version: 1
name: bad
steps:
  - id: a
    uses: forget
    with:
      repo_name: repo
      keep_hourly: 1
`,
		"approval subsecond timeout": `version: 1
name: bad
steps:
  - id: a
    uses: approval
    with:
      timeout: 500ms
`,
		"approval subsecond 1500ms": `version: 1
name: bad
steps:
  - id: a
    uses: approval
    with:
      timeout: 1500ms
`,
		"approval non-positive timeout": `version: 1
name: bad
steps:
  - id: a
    uses: approval
    with:
      timeout: 0s
`,
		"approval negative timeout": `version: 1
name: bad
steps:
  - id: a
    uses: approval
    with:
      timeout: -5m
`,
		"approval invalid timeout": `version: 1
name: bad
steps:
  - id: a
    uses: approval
    with:
      timeout: soon
`,
		"approval non-string timeout": `version: 1
name: bad
steps:
  - id: a
    uses: approval
    with:
      timeout: 24
`,
		"approval unknown field": `version: 1
name: bad
steps:
  - id: a
    uses: approval
    with:
      approvers: [alice]
`,
		"approval non-string message": `version: 1
name: bad
steps:
  - id: a
    uses: approval
    with:
      message: 42
`,
	}
	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			if err := job.LintYAML(doc); err == nil {
				t.Fatalf("LintYAML(%s) unexpectedly succeeded", name)
			}
			if _, err := job.FormatYAML(doc); err == nil {
				t.Fatalf("FormatYAML(%s) unexpectedly succeeded", name)
			}
		})
	}
}

func TestYAMLResolveErrors(t *testing.T) {
	resolver := newFakeResolver()
	source := `version: 1
name: missing-backup
steps:
  - id: a
    uses: backup
    with:
      backup_name: does-not-exist
`
	if _, err := job.CompileYAML(context.Background(), source, resolver); err == nil {
		t.Fatal("CompileYAML() with missing backup should fail")
	}
	source = `version: 1
name: missing-hook
hooks:
  on_success: [missing-hook]
steps:
  - id: a
    uses: backup
    with:
      backup_name: x
`
	resolver.addBackup("x", "bkp-x")
	if _, err := job.CompileYAML(context.Background(), source, resolver); err == nil {
		t.Fatal("CompileYAML() with missing hook should fail")
	}
}

func TestCompiledJobRunsThroughExistingEngineDefinition(t *testing.T) {
	resolver := newFakeResolver()
	resolver.addBackup("photos", "bkp-photos")
	source := `version: 1
name: engine-compatible
steps:
  - id: first
    uses: backup
    with:
      backup_name: photos
  - id: second
    uses: backup
    with:
      backup_name: photos
`
	compiled, err := job.CompileYAML(context.Background(), source, resolver)
	if err != nil {
		t.Fatalf("CompileYAML() error = %v", err)
	}
	plan, err := job.Compile(job.ModeGraph, compiled.Definition())
	if err != nil {
		t.Fatalf("Compile(engine definition) error = %v", err)
	}
	if got := plan.Order; len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("plan order = %v", got)
	}
	if node := plan.Node("first"); node == nil || node.Step.Params["backup_id"] != "bkp-photos" {
		t.Fatalf("first compiled node = %+v", node)
	}
}

func TestYAMLRoundTripOnDefaults(t *testing.T) {
	resolver := newFakeResolver()
	resolver.addBackup("photos-daily", "bkp-photos")
	tests := map[string]struct {
		source    string
		canonical string
	}{
		"only cron": {
			source: `version: 1
name: cron-only
on:
  cron: "0 3 * * *"
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
`,
			canonical: `version: 1
name: cron-only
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
			source: `version: 1
name: timezone-only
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
name: timezone-only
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
			formatted, err := job.FormatYAML(test.source)
			if err != nil {
				t.Fatalf("FormatYAML(source) error = %v", err)
			}
			if string(formatted) != test.canonical {
				t.Fatalf("FormatYAML(source) mismatch:\n--- got ---\n%s\n--- want ---\n%s", formatted, test.canonical)
			}
			compiled, err := job.CompileYAML(context.Background(), test.source, resolver)
			if err != nil {
				t.Fatalf("CompileYAML() error = %v", err)
			}
			if compiled.On == nil || compiled.On.Timezone != testTimezoneFor(test.canonical) || compiled.On.Overlap != "skip" {
				t.Fatalf("compiled.On = %+v", compiled.On)
			}
			stored := simulateDB(t, compiled)
			rendered, err := job.RenderYAML(context.Background(), stored, resolver)
			if err != nil {
				t.Fatalf("RenderYAML() error = %v", err)
			}
			reformatted, err := job.FormatYAML(rendered)
			if err != nil {
				t.Fatalf("FormatYAML(rendered) error = %v", err)
			}
			if string(rendered) != test.canonical || string(reformatted) != test.canonical {
				t.Fatalf("round-trip mismatch:\n--- rendered ---\n%s\n--- formatted ---\n%s\n--- want ---\n%s", rendered, reformatted, test.canonical)
			}
		})
	}
}

func testTimezoneFor(canonical string) string {
	if strings.Contains(canonical, "Europe/Berlin") {
		return "Europe/Berlin"
	}
	return "UTC"
}

func TestRenderYAMLRawJobYAMLHooksUseNamesDirectly(t *testing.T) {
	parsed, err := job.ParseYAML([]byte(`version: 1
name: raw-hooks
hooks:
  on_start: [uptime-kuma]
  on_failure: [alert-webhook]
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
`))
	if err != nil {
		t.Fatalf("ParseYAML() error = %v", err)
	}
	for _, input := range []any{parsed, *parsed} {
		rendered, err := job.RenderYAML(context.Background(), input, nil)
		if err != nil {
			t.Fatalf("RenderYAML(raw JobYAML, nil reverse) error = %v", err)
		}
		text := string(rendered)
		if !strings.Contains(text, "on_start: [uptime-kuma]") || !strings.Contains(text, "on_failure: [alert-webhook]") {
			t.Fatalf("raw YAML hooks were not rendered directly:\n%s", text)
		}
	}
}

func assertYAMLRoundTrip(t *testing.T, resolver *fakeResolver, canonical string) *job.CompiledJob {
	t.Helper()
	formatted, err := job.FormatYAML(canonical)
	if err != nil {
		t.Fatalf("FormatYAML(canonical) error = %v", err)
	}
	if string(formatted) != canonical {
		t.Fatalf("source document is not canonical:\n--- formatted ---\n%s\n--- want ---\n%s", formatted, canonical)
	}
	compiled, err := job.CompileYAML(context.Background(), canonical, resolver)
	if err != nil {
		t.Fatalf("CompileYAML() error = %v", err)
	}
	stored := simulateDB(t, compiled)
	rendered, err := job.RenderYAML(context.Background(), stored, resolver)
	if err != nil {
		t.Fatalf("RenderYAML() error = %v", err)
	}
	if string(rendered) != canonical {
		t.Fatalf("RenderYAML() mismatch:\n--- got ---\n%s\n--- want ---\n%s", rendered, canonical)
	}
	reformatted, err := job.FormatYAML(rendered)
	if err != nil {
		t.Fatalf("FormatYAML(rendered) error = %v", err)
	}
	if string(reformatted) != canonical {
		t.Fatalf("FormatYAML(rendered) mismatch:\n--- got ---\n%s\n--- want ---\n%s", reformatted, canonical)
	}
	return compiled
}

func TestYAMLRoundTripAllBuiltInActions(t *testing.T) {
	resolver := newFakeResolver()
	resolver.addBackup("photos-daily", "bkp-photos")
	resolver.addRepo("repo-daily", "repo-1")

	tests := map[string]string{
		"check": `version: 1
name: check-job
steps:
  - id: verify
    uses: check
    with:
      repo_name: repo-daily
      read_data_subset: 10%
`,
		"forget": `version: 1
name: forget-job
steps:
  - id: prune
    uses: forget
    with:
      repo_name: repo-daily
      keep_daily: 7
      keep_last: 5
      keep_monthly: 6
      keep_weekly: 4
      prune: true
`,
		"approval explicit timeout": `version: 1
name: approval-job
steps:
  - id: gate
    uses: approval
    with:
      timeout: 2h
      message: Approve nightly cleanup
`,
		"approval omitted timeout": `version: 1
name: approval-default
steps:
  - id: gate
    uses: approval
`,
		"approval canonicalizes duration": `version: 1
name: approval-duration
steps:
  - id: gate
    uses: approval
    with:
      timeout: 1h30m
`,
	}
	for name, canonical := range tests {
		t.Run(name, func(t *testing.T) {
			assertYAMLRoundTrip(t, resolver, canonical)
		})
	}

	t.Run("approval timeout is populated in definition", func(t *testing.T) {
		compiled, err := job.CompileYAML(context.Background(), `version: 1
name: approval-default
steps:
  - id: gate
    uses: approval
`, resolver)
		if err != nil {
			t.Fatalf("CompileYAML() error = %v", err)
		}
		step := compiled.Definition().Steps[0]
		if step.ApprovalTimeout != job.DefaultApprovalTimeout || step.ApprovalTimeoutSec != int(job.DefaultApprovalTimeout/time.Second) {
			t.Fatalf("approval definition timeout = %v/%d", step.ApprovalTimeout, step.ApprovalTimeoutSec)
		}

		compiled, err = job.CompileYAML(context.Background(), `version: 1
name: approval-explicit
steps:
  - id: gate
    uses: approval
    with:
      timeout: 90m
      message: Confirm
`, resolver)
		if err != nil {
			t.Fatalf("CompileYAML(explicit) error = %v", err)
		}
		step = compiled.Definition().Steps[0]
		if step.ApprovalTimeout != 90*time.Minute || step.ApprovalTimeoutSec != 5400 {
			t.Fatalf("approval explicit timeout = %v/%d", step.ApprovalTimeout, step.ApprovalTimeoutSec)
		}
		if step.Params["message"] != "Confirm" {
			t.Fatalf("approval message param = %v", step.Params)
		}
	})

	t.Run("check and forget resolve names to ids and render live names", func(t *testing.T) {
		source := `version: 1
name: repo-live
steps:
  - id: verify
    uses: check
    with:
      repo_name: repo-daily
  - id: prune
    uses: forget
    with:
      repo_name: repo-daily
      prune: false
`
		compiled, err := job.CompileYAML(context.Background(), source, resolver)
		if err != nil {
			t.Fatalf("CompileYAML() error = %v", err)
		}
		if got := compiled.Steps[0].Params["repo_id"]; got != "repo-1" {
			t.Fatalf("check repo_id = %v, want repo-1", got)
		}
		if got := compiled.Steps[1].Params["repo_id"]; got != "repo-1" {
			t.Fatalf("forget repo_id = %v, want repo-1", got)
		}
		stored := simulateDB(t, compiled)
		resolver.renameRepo("repo-1", "repo-renamed")
		defer resolver.renameRepo("repo-1", "repo-daily")
		rendered, err := job.RenderYAML(context.Background(), stored, resolver)
		if err != nil {
			t.Fatalf("RenderYAML() error = %v", err)
		}
		text := string(rendered)
		if !strings.Contains(text, "repo_name: repo-renamed") || strings.Contains(text, "repo-daily") {
			t.Fatalf("RenderYAML did not live-resolve renamed repository:\n%s", text)
		}
		if !strings.Contains(text, "prune: false") {
			t.Fatalf("RenderYAML dropped explicit prune false:\n%s", text)
		}
	})

	t.Run("check and forget accept repo_id fallback", func(t *testing.T) {
		doc := `version: 1
name: repo-id-fallback
steps:
  - id: verify
    uses: check
    with:
      repo_id: repo-1
  - id: prune
    uses: forget
    with:
      repo_id: repo-1
      keep_last: 2
`
		compiled, err := job.CompileYAML(context.Background(), doc, resolver)
		if err != nil {
			t.Fatalf("CompileYAML() error = %v", err)
		}
		rendered, err := job.RenderYAML(context.Background(), compiled, resolver)
		if err != nil {
			t.Fatalf("RenderYAML() error = %v", err)
		}
		text := string(rendered)
		if !strings.Contains(text, "repo_name: repo-daily") || strings.Contains(text, "repo_id:") {
			t.Fatalf("RenderYAML did not render repo_name:\n%s", text)
		}
	})
}

func TestYAMLRoundTripPaddedStringParams(t *testing.T) {
	resolver := newFakeResolver()
	resolver.addBackup("backup-a", "bkp-a")
	resolver.addRepo("repo-daily", "repo-1")

	const input = `version: 1
name: padded-params
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: " backup-a "
  - id: verify
    uses: check
    with:
      repo_name: " repo-daily "
      read_data_subset: " 10% "
  - id: prune
    uses: forget
    with:
      repo_name: " repo-daily "
      keep_last: 3
`

	formatted, err := job.FormatYAML(input)
	if err != nil {
		t.Fatalf("FormatYAML(input) error = %v", err)
	}
	text := string(formatted)
	for _, padded := range []string{`" backup-a "`, `" repo-daily "`, `" 10% "`} {
		if strings.Contains(text, padded) {
			t.Fatalf("FormatYAML did not trim %s:\n%s", padded, text)
		}
	}

	compiled, err := job.CompileYAML(context.Background(), input, resolver)
	if err != nil {
		t.Fatalf("CompileYAML() error = %v", err)
	}
	stored := simulateDB(t, compiled)
	rendered, err := job.RenderYAML(context.Background(), stored, resolver)
	if err != nil {
		t.Fatalf("RenderYAML() error = %v", err)
	}
	reformatted, err := job.FormatYAML(rendered)
	if err != nil {
		t.Fatalf("FormatYAML(RenderYAML(DB(CompileYAML(input)))) error = %v", err)
	}
	if string(formatted) != string(reformatted) {
		t.Fatalf("padded params round-trip mismatch:\n--- FormatYAML(input) ---\n%s\n--- FormatYAML(RenderYAML(DB(CompileYAML(input)))) ---\n%s", formatted, reformatted)
	}
}

func TestFormatYAMLTrimsIDStringParams(t *testing.T) {
	const input = `version: 1
name: padded-ids
steps:
  - id: run_photos
    uses: backup
    with:
      backup_id: " bkp-a "
  - id: verify
    uses: check
    with:
      repo_id: " repo-1 "
      read_data_subset: " 10% "
  - id: prune
    uses: forget
    with:
      repo_id: " repo-1 "
      prune: true
`
	formatted, err := job.FormatYAML(input)
	if err != nil {
		t.Fatalf("FormatYAML(input) error = %v", err)
	}
	text := string(formatted)
	for _, want := range []string{"backup_id: bkp-a", "repo_id: repo-1", "read_data_subset: 10%"} {
		if !strings.Contains(text, want) {
			t.Fatalf("FormatYAML output missing %q:\n%s", want, text)
		}
	}
	for _, padded := range []string{`" bkp-a "`, `" repo-1 "`, `" 10% "`} {
		if strings.Contains(text, padded) {
			t.Fatalf("FormatYAML did not trim %s:\n%s", padded, text)
		}
	}
}

func TestYAMLRoundTripCombinedDAGPipeline(t *testing.T) {
	resolver := newFakeResolver()
	resolver.addBackup("photos-daily", "bkp-photos")
	resolver.addRepo("repo-daily", "repo-1")
	resolver.addHook("uptime-kuma", "hook-uptime")
	resolver.addHook("alert-webhook", "hook-alert")

	const canonical = `version: 1
name: full-pipeline
on:
  cron: "0 3 * * *"
  timezone: Asia/Shanghai
  overlap: skip
hooks:
  on_start: [uptime-kuma]
  on_success: [uptime-kuma]
  on_failure: [alert-webhook]
steps:
  - id: run_photos
    uses: backup
    needs: []
    with:
      backup_name: photos-daily
    timeout: 2h
    retry:
      limit: 2
      interval: 30s
    continue_on: failure
  - id: gate
    uses: approval
    needs: []
    with:
      timeout: 30m
      message: Approve prune
  - id: verify
    uses: check
    needs: [run_photos, gate]
    with:
      repo_name: repo-daily
      read_data_subset: 10%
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
	compiled := assertYAMLRoundTrip(t, resolver, canonical)
	if len(compiled.Steps) != 4 {
		t.Fatalf("compiled steps = %d, want 4", len(compiled.Steps))
	}
	plan, err := job.Compile(job.ModeGraph, compiled.Definition())
	if err != nil {
		t.Fatalf("Compile(engine definition) error = %v", err)
	}
	if len(plan.Order) != 4 {
		t.Fatalf("plan order = %v", plan.Order)
	}
	gate := plan.Node("gate")
	if gate == nil || gate.Step.ApprovalTimeoutSec != 1800 {
		t.Fatalf("gate step = %+v", gate)
	}
	if node := plan.Node("verify"); node == nil || len(node.Depends) != 2 {
		t.Fatalf("verify node = %+v", node)
	}
}

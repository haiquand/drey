package job_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/job"
)

type fakeResolver struct {
	backupsByName map[string]string
	backupsByID   map[string]string
	hooksByName   map[string]string
	hooksByID     map[string]string
}

func newFakeResolver() *fakeResolver {
	return &fakeResolver{
		backupsByName: make(map[string]string),
		backupsByID:   make(map[string]string),
		hooksByName:   make(map[string]string),
		hooksByID:     make(map[string]string),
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
	if len(names) != 1 || names[0] != "backup" {
		t.Fatalf("default registry names = %v, want [backup]", names)
	}
	if _, ok := registry.Get("check"); ok {
		t.Fatal("check must not be registered in Job YAML v1")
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
		"unknown action check": `version: 1
name: bad
steps:
  - id: a
    uses: check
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

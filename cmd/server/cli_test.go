package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/job"
)

const canonicalCLIYAML = `version: 1
name: nightly-photos
on:
  cron: "0 3 * * *"
  timezone: Asia/Shanghai
  overlap: skip
steps:
  - id: run_photos
    uses: backup
    with:
      backup_name: photos-daily
    timeout: 2h
    retry:
      limit: 2
      interval: 30s
`

func TestFmtCommandFormatsFileAndStdin(t *testing.T) {
	t.Parallel()
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(canonicalCLIYAML), &bytes.Buffer{}); err != nil {
		t.Fatalf("fmt - error = %v", err)
	}
	var out bytes.Buffer
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(canonicalCLIYAML), &out); err != nil {
		t.Fatalf("fmt - error = %v", err)
	}
	if out.String() != canonicalCLIYAML {
		t.Fatalf("fmt stdin output mismatch:\n%s", out.String())
	}

	path := filepath.Join(t.TempDir(), "job.yaml")
	if err := os.WriteFile(path, []byte(canonicalCLIYAML), 0o640); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := runTestCmd(t.Context(), []string{"fmt", "-w", path}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("fmt -w error = %v", err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read formatted file: %v", err)
	}
	if string(written) != canonicalCLIYAML {
		t.Fatalf("fmt -w output mismatch:\n%s", written)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat formatted file: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("fmt -w changed file mode to %04o, want 0640", info.Mode().Perm())
	}
}

func TestFmtCommandRejectsInvalidYAML(t *testing.T) {
	t.Parallel()
	invalid := `version: 1
name: broken
steps:
  - id: a
    uses: sh
    with:
      script: echo hi
`
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(invalid), &bytes.Buffer{}); err == nil {
		t.Fatal("fmt accepted an unregistered action")
	}
	if err := runTestCmd(t.Context(), []string{"fmt", "-w", "-"}, envMap(nil), strings.NewReader(canonicalCLIYAML), &bytes.Buffer{}); err == nil {
		t.Fatal("fmt -w - should fail")
	}
	if err := runTestCmd(t.Context(), []string{"fmt"}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("fmt without a file should fail")
	}
}

func TestLintCommandAcceptsValidAndRejectsInvalid(t *testing.T) {
	t.Parallel()
	if err := runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(canonicalCLIYAML), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint valid error = %v", err)
	}
	invalidCases := map[string]string{
		"unknown action": `version: 1
name: broken
steps:
  - id: a
    uses: restore
`,
		"check missing repo": `version: 1
name: broken
steps:
  - id: a
    uses: check
`,
		"approval subsecond": `version: 1
name: broken
steps:
  - id: a
    uses: approval
    with:
      timeout: 500ms
`,
		"cycle": `version: 1
name: broken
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
		"invalid cron": `version: 1
name: broken
on:
  cron: "* *"
steps:
  - id: a
    uses: backup
    with:
      backup_name: a
`,
		"unknown field": `version: 1
name: broken
mode: graph
steps:
  - id: a
    uses: backup
    with:
      backup_name: a
`,
	}
	for name, doc := range invalidCases {
		t.Run(name, func(t *testing.T) {
			if err := runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(doc), &bytes.Buffer{}); err == nil {
				t.Fatalf("lint accepted %s", name)
			}
		})
	}
}

func TestRunDispatchesCLIWithoutOpeningStore(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(canonicalCLIYAML), &out); err != nil {
		t.Fatalf("fmt error = %v", err)
	}
	if out.String() != canonicalCLIYAML {
		t.Fatalf("dispatched fmt output mismatch:\n%s", out.String())
	}
	if err := runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(canonicalCLIYAML), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint error = %v", err)
	}
}

const allActionsCLIYAML = `version: 1
name: all-actions
on:
  cron: "0 3 * * *"
  timezone: UTC
  overlap: skip
steps:
  - id: backup
    uses: backup
    with:
      backup_name: photos-daily
  - id: approve
    uses: approval
    with:
      timeout: 1h
      message: Continue cleanup
  - id: verify
    uses: check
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

func TestCLIFmtAndLintAllBuiltInActions(t *testing.T) {
	t.Parallel()
	if err := runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(allActionsCLIYAML), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint all actions error = %v", err)
	}
	var out bytes.Buffer
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(allActionsCLIYAML), &out); err != nil {
		t.Fatalf("fmt all actions error = %v", err)
	}
	if out.String() != allActionsCLIYAML {
		t.Fatalf("fmt all-actions output mismatch:\n--- got ---\n%s\n--- want ---\n%s", out.String(), allActionsCLIYAML)
	}
	again, err := job.FormatYAML(out.Bytes())
	if err != nil {
		t.Fatalf("FormatYAML(second pass) error = %v", err)
	}
	if string(again) != allActionsCLIYAML {
		t.Fatalf("fmt is not idempotent:\n%s", again)
	}
}

const cliBundleYAML = `version: 1

repositories:
  - name: local-main
    type: local
    location: /var/lib/drey/repo
    password: "pw"

sources:
  - name: photos
    paths:
      - /data/photos

hooks:
  - name: alert
    http:
      url: https://example.com/hook

backups:
  - name: photos-daily
    repo_name: local-main
    source_name: photos
    tags: [daily]

jobs:
  - name: nightly
    hooks:
      on_success: [alert]
    steps:
      - id: run
        uses: backup
        with:
          backup_name: photos-daily
      - id: verify
        uses: check
        with:
          repo_name: local-main
`

func TestLintCommandBundleStdin(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(cliBundleYAML), &out); err != nil {
		t.Fatalf("lint -, bundle error = %v", err)
	}
	invalid := strings.Replace(cliBundleYAML, "source_name: photos", "source_name: missing-source", 1)
	if err := runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(invalid), &bytes.Buffer{}); err == nil {
		t.Fatal("lint accepted bundle with missing source reference")
	}
	unknown := strings.Replace(cliBundleYAML, `location: /var/lib/drey/repo`, "location: /var/lib/drey/repo\n    confirm_repo_name: local-main", 1)
	err := runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(unknown), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "confirm_repo_name") {
		t.Fatalf("lint unknown field error = %v", err)
	}
}

func TestLintCommandDirectoryAndDefaultCurrentDirectory(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	write("shared/repos.yaml", `version: 1
repositories:
  - name: local-main
    type: local
    location: /var/lib/drey/repo
`)
	write("shared/sources.yaml", `version: 1
sources:
  - name: photos
    paths:
      - /data/photos
`)
	write("photos/pipeline.yaml", `version: 1
hooks:
  - name: alert
    http:
      url: https://example.com/hook
backups:
  - name: photos-daily
    repo_name: local-main
    source_name: photos
jobs:
  - name: nightly
    hooks:
      on_success: [alert]
    steps:
      - id: run
        uses: backup
        with:
          backup_name: photos-daily
      - id: verify
        uses: check
        with:
          repo_name: local-main
`)
	if err := runTestCmd(t.Context(), []string{"lint", dir}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint dir error = %v", err)
	}
	// 0 args scans ".".
	t.Chdir(dir)
	if err := runTestCmd(t.Context(), []string{"lint"}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint 0 args error = %v", err)
	}
	// Explicit mixed dir + file scan paths also work.
	if err := runTestCmd(t.Context(), []string{"lint", filepath.Join(dir, "shared"), filepath.Join(dir, "photos", "pipeline.yaml")}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint mixed paths error = %v", err)
	}
	// Duplicate across files reports both file:line locations.
	write("photos/dup.yaml", `version: 1
repositories:
  - name: local-main
    type: local
    location: /var/lib/drey/other
`)
	err := runTestCmd(t.Context(), []string{"lint", dir}, envMap(nil), strings.NewReader(""), &bytes.Buffer{})
	if err == nil {
		t.Fatal("lint accepted duplicate repository name across files")
	}
	for _, want := range []string{
		filepath.Join("shared", "repos.yaml") + ":3",
		filepath.Join("photos", "dup.yaml") + ":3",
	} {
		if !strings.Contains(filepath.ToSlash(err.Error()), filepath.ToSlash(want)) {
			t.Fatalf("duplicate error missing %s: %v", want, err)
		}
	}
}

func TestFmtCommandBundleAndSingleJob(t *testing.T) {
	t.Parallel()
	var bundleOut bytes.Buffer
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(cliBundleYAML), &bundleOut); err != nil {
		t.Fatalf("fmt bundle stdin error = %v", err)
	}
	formatted := bundleOut.String()
	if !strings.Contains(formatted, "version: 1\nrepositories:") {
		t.Fatalf("formatted bundle missing canonical sections:\n%s", formatted)
	}
	var second bytes.Buffer
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(formatted), &second); err != nil {
		t.Fatalf("fmt bundle second pass error = %v", err)
	}
	if second.String() != formatted {
		t.Fatalf("bundle fmt not idempotent:\n--- once ---\n%s\n--- twice ---\n%s", formatted, second.String())
	}
	// Single Job YAML still uses the Job renderer.
	singleOut := bytes.Buffer{}
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader("version: 1\nname: legacy\nsteps:\n  - id: approve\n    uses: approval\n"), &singleOut); err != nil {
		t.Fatalf("fmt single job error = %v", err)
	}
	if strings.Contains(singleOut.String(), "repositories:") || !strings.Contains(singleOut.String(), "name: legacy") {
		t.Fatalf("single job output unexpected:\n%s", singleOut.String())
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.yaml")
	if err := os.WriteFile(path, []byte(cliBundleYAML), 0o640); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := runTestCmd(t.Context(), []string{"fmt", "-w", path}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("fmt -w bundle error = %v", err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read formatted bundle: %v", err)
	}
	if string(written) != formatted {
		t.Fatalf("bundle fmt -w mismatch:\n--- got ---\n%s\n--- want ---\n%s", written, formatted)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("bundle fmt -w mode = %04o, want 0640", info.Mode().Perm())
	}
	// Unknown field in bundle is rejected by fmt.
	bad := strings.Replace(cliBundleYAML, "source_name: photos", "source_name: photos\n    extra_field: nope", 1)
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(bad), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "extra_field") {
		t.Fatalf("fmt unknown field error = %v", err)
	}
	// Unresolved cross-file references in a full Bundle are rejected by fmt.
	unresolved := strings.Replace(cliBundleYAML, "repo_name: local-main", "repo_name: missing-repo", 1)
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(unresolved), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "unknown repository") {
		t.Fatalf("fmt unresolved reference error = %v", err)
	}
}

func TestFmtCommandBundleWithBackupAndRepoIDs(t *testing.T) {
	t.Parallel()
	bundle := `version: 1
jobs:
  - name: nightly-ids
    steps:
      - id: run
        uses: backup
        with:
          backup_id: bkp-1
      - id: verify
        uses: check
        with:
          repo_id: repo-1
`
	var out bytes.Buffer
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(bundle), &out); err != nil {
		t.Fatalf("fmt bundle ids error = %v", err)
	}
	formatted := out.String()
	for _, want := range []string{"backup_id: bkp-1", "repo_id: repo-1"} {
		if !strings.Contains(formatted, want) {
			t.Fatalf("formatted bundle ids missing %q:\n%s", want, formatted)
		}
	}
	var second bytes.Buffer
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(formatted), &second); err != nil {
		t.Fatalf("fmt bundle ids second pass error = %v", err)
	}
	if second.String() != formatted {
		t.Fatalf("bundle id fmt not idempotent:\n--- once ---\n%s\n--- twice ---\n%s", formatted, second.String())
	}
}

func TestLintCommandLegacySingleJobFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	jobPath := filepath.Join(dir, "job.yaml")
	legacy := `version: 1
name: legacy-all-actions
hooks:
  on_start: [hook-start]
  on_success: [hook-success]
  on_failure: [hook-failure]
steps:
  - id: run
    uses: backup
    with:
      backup_name: photos-daily
  - id: verify
    uses: check
    with:
      repo_name: repo-daily
  - id: prune
    uses: forget
    with:
      repo_name: repo-daily
      keep_last: 3
`
	if err := os.WriteFile(jobPath, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runTestCmd(t.Context(), []string{"lint", jobPath}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint legacy job file error = %v", err)
	}
	if err := runTestCmd(t.Context(), []string{"lint", dir}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint dir with single legacy job error = %v", err)
	}
	// Adding a second document turns on strict Bundle cross-reference checks.
	if err := os.WriteFile(filepath.Join(dir, "other.yaml"), []byte(`version: 1
sources:
  - name: extra-source
    paths:
      - /data/extra
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runTestCmd(t.Context(), []string{"lint", dir}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("lint accepted multi-file scan with unresolved legacy job references")
	}
	// The standalone explicit file still keeps Job YAML offline semantics.
	if err := runTestCmd(t.Context(), []string{"lint", jobPath}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint explicit legacy job with sibling file error = %v", err)
	}
}

func TestLintAndFmtRejectConflictingSourceBackupAgentName(t *testing.T) {
	t.Parallel()
	const conflictBundle = `version: 1
repositories:
  - name: local-main
    type: local
    location: /var/lib/drey/repo
sources:
  - name: photos
    paths:
      - /data/photos
    agent_name: agent-alpha
backups:
  - name: photos-daily
    repo_name: local-main
    source_name: photos
    agent_name: agent-beta
`
	for name, fn := range map[string]func() error{
		"lint stdin": func() error { return runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(conflictBundle), &bytes.Buffer{}) },
		"fmt stdin":  func() error { return runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(conflictBundle), &bytes.Buffer{}) },
	} {
		err := fn()
		if err == nil {
			t.Fatalf("%s accepted conflicting source/backup agent_name", name)
		}
		for _, want := range []string{"conflicts", "photos-daily", "photos", "agent-alpha", "agent-beta"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("%s error = %v, want substring %q", name, err, want)
			}
		}
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sources.yaml"), []byte(`version: 1
repositories:
  - name: local-main
    type: local
    location: /var/lib/drey/repo
sources:
  - name: photos
    paths:
      - /data/photos
    agent_name: agent-alpha
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backups.yaml"), []byte(`version: 1
backups:
  - name: photos-daily
    repo_name: local-main
    source_name: photos
    agent_name: agent-beta
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runTestCmd(t.Context(), []string{"lint", dir}, envMap(nil), strings.NewReader(""), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("lint dir conflict error = %v, want conflict error", err)
	}

	matchingBundle := strings.Replace(conflictBundle, "agent_name: agent-beta", "agent_name: agent-alpha", 1)
	if err := runTestCmd(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(matchingBundle), &bytes.Buffer{}); err != nil {
		t.Fatalf("lint stdin matching agent_name error = %v", err)
	}
	if err := runTestCmd(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(matchingBundle), &bytes.Buffer{}); err != nil {
		t.Fatalf("fmt stdin matching agent_name error = %v", err)
	}
}

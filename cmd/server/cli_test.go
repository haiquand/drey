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
	if err := runFmtCommand([]string{"-"}, strings.NewReader(canonicalCLIYAML), &bytes.Buffer{}); err != nil {
		t.Fatalf("runFmtCommand(-) error = %v", err)
	}
	var out bytes.Buffer
	if err := runFmtCommand([]string{"-"}, strings.NewReader(canonicalCLIYAML), &out); err != nil {
		t.Fatalf("runFmtCommand(-) error = %v", err)
	}
	if out.String() != canonicalCLIYAML {
		t.Fatalf("fmt stdin output mismatch:\n%s", out.String())
	}

	path := filepath.Join(t.TempDir(), "job.yaml")
	if err := os.WriteFile(path, []byte(canonicalCLIYAML), 0o640); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := runFmtCommand([]string{"-w", path}, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatalf("runFmtCommand(-w) error = %v", err)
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
	invalid := `version: 1
name: broken
steps:
  - id: a
    uses: sh
    with:
      script: echo hi
`
	if err := runFmtCommand([]string{"-"}, strings.NewReader(invalid), &bytes.Buffer{}); err == nil {
		t.Fatal("fmt accepted an unregistered action")
	}
	if err := runFmtCommand([]string{"-w", "-"}, strings.NewReader(canonicalCLIYAML), &bytes.Buffer{}); err == nil {
		t.Fatal("fmt -w - should fail")
	}
	if err := runFmtCommand(nil, strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("fmt without a file should fail")
	}
}

func TestLintCommandAcceptsValidAndRejectsInvalid(t *testing.T) {
	if err := runLintCommand([]string{"-"}, strings.NewReader(canonicalCLIYAML), &bytes.Buffer{}); err != nil {
		t.Fatalf("runLintCommand(valid) error = %v", err)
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
			if err := runLintCommand([]string{"-"}, strings.NewReader(doc), &bytes.Buffer{}); err == nil {
				t.Fatalf("lint accepted %s", name)
			}
		})
	}
}

func TestRunDispatchesCLIWithoutOpeningStore(t *testing.T) {
	var out bytes.Buffer
	if err := runWithIO(t.Context(), []string{"fmt", "-"}, envMap(nil), strings.NewReader(canonicalCLIYAML), &out); err != nil {
		t.Fatalf("runWithIO(fmt) error = %v", err)
	}
	if out.String() != canonicalCLIYAML {
		t.Fatalf("dispatched fmt output mismatch:\n%s", out.String())
	}
	if err := runWithIO(t.Context(), []string{"lint", "-"}, envMap(nil), strings.NewReader(canonicalCLIYAML), &bytes.Buffer{}); err != nil {
		t.Fatalf("runWithIO(lint) error = %v", err)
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
	if err := runLintCommand([]string{"-"}, strings.NewReader(allActionsCLIYAML), &bytes.Buffer{}); err != nil {
		t.Fatalf("runLintCommand(all actions) error = %v", err)
	}
	var out bytes.Buffer
	if err := runFmtCommand([]string{"-"}, strings.NewReader(allActionsCLIYAML), &out); err != nil {
		t.Fatalf("runFmtCommand(all actions) error = %v", err)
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

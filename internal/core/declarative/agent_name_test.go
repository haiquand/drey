package declarative_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/declarative"
)

func TestBackupAgentNameParseFormatRoundTrip(t *testing.T) {
	input := `version: 1
repositories:
  - name: main
    type: local
    location: /srv/restic/main
    password: "pw"
sources:
  - name: docs
    paths: [/data/docs]
backups:
  - name: docs-daily
    repo_name: main
    source_name: docs
    agent_name: edge-agent
    tags: [daily]
    retention:
      keep_last: 3
`
	bundle, err := declarative.ParseFile("agent.yaml", []byte(input))
	if err != nil {
		t.Fatalf("ParseFile() error = %v", err)
	}
	if len(bundle.Backups) != 1 || bundle.Backups[0].AgentName != "edge-agent" {
		t.Fatalf("Backups = %+v, want agent_name edge-agent", bundle.Backups)
	}
	spec := bundle.Backups[0]
	single, err := declarative.FormatBackupYAML(&spec)
	if err != nil {
		t.Fatalf("FormatBackupYAML() error = %v", err)
	}
	if !strings.Contains(string(single), "agent_name: edge-agent") {
		t.Fatalf("single backup YAML missing agent_name:\n%s", single)
	}
	reparsed, err := declarative.ParseFile("single.yaml", single)
	if err != nil {
		t.Fatalf("ParseDocument(single) error = %v\n%s", err, single)
	}
	if reparsed.Backups[0].AgentName != "edge-agent" {
		t.Fatalf("reparsed agent_name = %q, want edge-agent", reparsed.Backups[0].AgentName)
	}

	bundleYAML, err := declarative.FormatBundleYAML(bundle)
	if err != nil {
		t.Fatalf("FormatBundleYAML() error = %v", err)
	}
	if !strings.Contains(string(bundleYAML), "agent_name: edge-agent") {
		t.Fatalf("bundle YAML missing agent_name:\n%s", bundleYAML)
	}
	viaFormat, err := declarative.FormatYAML(string(bundleYAML))
	if err != nil {
		t.Fatalf("FormatYAML() error = %v", err)
	}
	if !bytes.Equal(viaFormat, bundleYAML) {
		t.Fatalf("FormatYAML is not idempotent:\n--- once ---\n%s\n--- twice ---\n%s", bundleYAML, viaFormat)
	}

	// Omitting agent_name keeps the field empty and omits it from rendered YAML.
	withoutAgent := strings.Replace(string(bundleYAML), "    agent_name: edge-agent\n", "", 1)
	parsedWithout, err := declarative.ParseFile("no-agent.yaml", []byte(withoutAgent))
	if err != nil {
		t.Fatalf("ParseFile(without agent) error = %v", err)
	}
	if parsedWithout.Backups[0].AgentName != "" {
		t.Fatalf("AgentName = %q, want empty", parsedWithout.Backups[0].AgentName)
	}
	renderedWithout, err := declarative.FormatBundleYAML(parsedWithout)
	if err != nil {
		t.Fatalf("FormatBundleYAML(without agent) error = %v", err)
	}
	if strings.Contains(string(renderedWithout), "agent_name") {
		t.Fatalf("rendered YAML unexpectedly includes agent_name:\n%s", renderedWithout)
	}
}

func TestBackupAgentNameValidation(t *testing.T) {
	valid := `version: 1
repositories:
  - name: main
    type: local
    location: /srv/restic/main
    password: "pw"
sources:
  - name: docs
    paths: [/data/docs]
backups:
  - name: docs-daily
    repo_name: main
    source_name: docs
    agent_name: %s
`
	cases := []struct {
		name     string
		value    string
		wantErr  string
		rawLabel string
	}{
		{name: "empty", value: `"   "`, wantErr: "agent_name must not be empty"},
		{name: "numeric type", value: "123", wantErr: "agent_name must be a string"},
		{name: "control char", value: `"edge\nagent"`, wantErr: "agent_name must not contain control characters"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := declarative.ParseFile("bad.yaml", []byte(fmt.Sprintf(valid, tc.value)))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ParseFile() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestSourceAgentNameParseFormatRoundTrip(t *testing.T) {
	input := `version: 1
repositories:
  - name: main
    type: local
    location: /srv/restic/main
    password: "pw"
sources:
  - name: docs
    paths:
      - /data/docs
    excludes:
      - "*.tmp"
    agent_name: edge-agent
backups:
  - name: docs-daily
    repo_name: main
    source_name: docs
`
	bundle, err := declarative.ParseFile("source-agent.yaml", []byte(input))
	if err != nil {
		t.Fatalf("ParseFile() error = %v", err)
	}
	if len(bundle.Sources) != 1 || bundle.Sources[0].AgentName != "edge-agent" {
		t.Fatalf("Sources = %+v, want agent_name edge-agent", bundle.Sources)
	}
	spec := bundle.Sources[0]
	single, err := declarative.FormatSourceYAML(&spec)
	if err != nil {
		t.Fatalf("FormatSourceYAML() error = %v", err)
	}
	if !strings.Contains(string(single), "agent_name: edge-agent") {
		t.Fatalf("single source YAML missing agent_name:\n%s", single)
	}
	reparsed, err := declarative.ParseFile("single-source.yaml", single)
	if err != nil {
		t.Fatalf("ParseFile(single) error = %v\n%s", err, single)
	}
	if len(reparsed.Sources) != 1 || reparsed.Sources[0].AgentName != "edge-agent" {
		t.Fatalf("reparsed Sources = %+v, want agent_name edge-agent", reparsed.Sources)
	}
	viaFormatSingle, err := declarative.FormatYAML(string(single))
	if err != nil {
		t.Fatalf("FormatYAML(single) error = %v", err)
	}
	if !bytes.Equal(viaFormatSingle, single) {
		t.Fatalf("FormatYAML(single) not idempotent:\n--- once ---\n%s\n--- twice ---\n%s", single, viaFormatSingle)
	}

	bundleYAML, err := declarative.FormatBundleYAML(bundle)
	if err != nil {
		t.Fatalf("FormatBundleYAML() error = %v", err)
	}
	if !strings.Contains(string(bundleYAML), "agent_name: edge-agent") {
		t.Fatalf("bundle YAML missing agent_name:\n%s", bundleYAML)
	}
	viaFormatBundle, err := declarative.FormatYAML(string(bundleYAML))
	if err != nil {
		t.Fatalf("FormatYAML(bundle) error = %v", err)
	}
	if !bytes.Equal(viaFormatBundle, bundleYAML) {
		t.Fatalf("FormatYAML(bundle) not idempotent:\n--- once ---\n%s\n--- twice ---\n%s", bundleYAML, viaFormatBundle)
	}

	// Omitting agent_name keeps the field empty and omits it from rendered YAML.
	withoutAgent := strings.Replace(string(bundleYAML), "    agent_name: edge-agent\n", "", 1)
	parsedWithout, err := declarative.ParseFile("no-source-agent.yaml", []byte(withoutAgent))
	if err != nil {
		t.Fatalf("ParseFile(without agent) error = %v", err)
	}
	if parsedWithout.Sources[0].AgentName != "" {
		t.Fatalf("AgentName = %q, want empty", parsedWithout.Sources[0].AgentName)
	}
	renderedWithout, err := declarative.FormatBundleYAML(parsedWithout)
	if err != nil {
		t.Fatalf("FormatBundleYAML(without agent) error = %v", err)
	}
	if strings.Contains(string(renderedWithout), "agent_name") {
		t.Fatalf("rendered YAML unexpectedly includes agent_name:\n%s", renderedWithout)
	}

	// Top-level agents: declaration is intentionally unsupported.
	withTopLevelAgents := "version: 1\nagents:\n  - name: edge-agent\nsources:\n  - name: docs\n    paths: [/data/docs]\n    agent_name: edge-agent\n"
	if _, err := declarative.ParseFile("top-level-agents.yaml", []byte(withTopLevelAgents)); err == nil || !strings.Contains(err.Error(), `unknown field "agents"`) {
		t.Fatalf("ParseFile(top-level agents) error = %v, want unknown field \"agents\"", err)
	}
}

func TestSourceAgentNameValidation(t *testing.T) {
	tmpl := `version: 1
sources:
  - name: docs
    paths: [/data/docs]
    agent_name: %s
`
	cases := []struct {
		name    string
		value   string
		wantErr string
	}{
		{name: "empty", value: `""`, wantErr: "agent_name must not be empty"},
		{name: "whitespace only", value: `"   "`, wantErr: "agent_name must not be empty"},
		{name: "leading whitespace", value: `" edge-agent"`, wantErr: "surrounding whitespace"},
		{name: "trailing whitespace", value: `"edge-agent "`, wantErr: "surrounding whitespace"},
		{name: "numeric type", value: "123", wantErr: "agent_name must be a string"},
		{name: "control char", value: `"edge\nagent"`, wantErr: "control characters"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := declarative.ParseFile("bad-source.yaml", []byte(fmt.Sprintf(tmpl, tc.value)))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ParseFile() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}

	// Programmatic ValidateBundle also enforces the same constraints.
	for _, bad := range []string{"   ", " edge-agent", "edge-agent ", "edge\tname"} {
		err := declarative.ValidateBundle(&declarative.Bundle{
			Version: declarative.BundleYAMLSchemaVersion,
			Sources: []declarative.SourceSpec{{Name: "docs", Paths: []string{"/data/docs"}, AgentName: bad}},
		})
		if err == nil {
			t.Fatalf("ValidateBundle(agent_name=%q) = nil, want error", bad)
		}
	}
}

func TestSourceBackupAgentNameConflictAcrossEntrypoints(t *testing.T) {
	const secret = "super-secret-repo-pw-259"
	conflictYAML := fmt.Sprintf(`version: 1
repositories:
  - name: main
    type: local
    location: /srv/restic/main
    password: %q
sources:
  - name: docs
    paths: [/data/docs]
    agent_name: agent-alpha
backups:
  - name: docs-daily
    repo_name: main
    source_name: docs
    agent_name: agent-beta
`, secret)

	assertConflictErr := func(t *testing.T, op string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s accepted conflicting source/backup agent_name", op)
		}
		if !errors.Is(err, declarative.ErrInvalidBundle) {
			t.Fatalf("%s error = %v, want ErrInvalidBundle", op, err)
		}
		msg := err.Error()
		for _, want := range []string{"docs-daily", "docs", "agent-alpha", "agent-beta", "conflicts"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("%s error = %q, want substring %q", op, msg, want)
			}
		}
		if strings.Contains(msg, secret) {
			t.Fatalf("%s error leaked repository secret", op)
		}
	}

	_, err := declarative.ParseFile("conflict.yaml", []byte(conflictYAML))
	assertConflictErr(t, "ParseFile", err)

	err = declarative.LintYAML(conflictYAML)
	assertConflictErr(t, "LintYAML", err)

	_, err = declarative.FormatYAML(conflictYAML)
	assertConflictErr(t, "FormatYAML", err)

	_, err = declarative.FormatYAMLFile("conflict.yaml", []byte(conflictYAML))
	assertConflictErr(t, "FormatYAMLFile", err)

	conflictBundle := &declarative.Bundle{
		Version: declarative.BundleYAMLSchemaVersion,
		Repositories: []declarative.RepositorySpec{
			{Name: "main", Type: declarative.RepositoryTypeLocal, Location: "/srv/restic/main", Password: secret},
		},
		Sources: []declarative.SourceSpec{
			{Name: "docs", Paths: []string{"/data/docs"}, AgentName: "agent-alpha"},
		},
		Backups: []declarative.BackupSpec{
			{Name: "docs-daily", RepoName: "main", SourceName: "docs", AgentName: "agent-beta"},
		},
	}
	assertConflictErr(t, "ValidateBundle", declarative.ValidateBundle(conflictBundle))
	assertConflictErr(t, "LintBundle", declarative.LintBundle(conflictBundle))
	assertConflictErr(t, "ValidateBundleWithOptions(Lookup)", declarative.ValidateBundleWithOptions(
		context.Background(),
		conflictBundle,
		declarative.ValidationOptions{Lookup: func(declarative.EntityKind, string) bool { return true }},
	))
	_, err = declarative.FormatBundleYAML(conflictBundle)
	assertConflictErr(t, "FormatBundleYAML", err)

	// Cross-file conflict via LintPaths / ParseFilesWithOptions.
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "sources.yaml")
	bkFile := filepath.Join(dir, "backups.yaml")
	if err := os.WriteFile(srcFile, []byte(fmt.Sprintf(`version: 1
repositories:
  - name: main
    type: local
    location: /srv/restic/main
    password: %q
sources:
  - name: docs
    paths: [/data/docs]
    agent_name: agent-alpha
`, secret)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bkFile, []byte(`version: 1
backups:
  - name: docs-daily
    repo_name: main
    source_name: docs
    agent_name: agent-beta
`), 0o600); err != nil {
		t.Fatal(err)
	}
	assertConflictErr(t, "LintPaths", declarative.LintPaths([]string{srcFile, bkFile}))
	assertConflictErr(t, "LintDir", declarative.LintDir(dir))

	// External source lookup (source not declared in bundle) must not trigger an in-bundle conflict.
	externalSourceBundle := &declarative.Bundle{
		Version: declarative.BundleYAMLSchemaVersion,
		Repositories: []declarative.RepositorySpec{
			{Name: "main", Type: declarative.RepositoryTypeLocal, Location: "/srv/restic/main"},
		},
		Backups: []declarative.BackupSpec{
			{Name: "docs-daily", RepoName: "main", SourceName: "external-docs", AgentName: "agent-beta"},
		},
	}
	if err := declarative.ValidateBundleWithOptions(
		context.Background(),
		externalSourceBundle,
		declarative.ValidationOptions{Lookup: func(declarative.EntityKind, string) bool { return true }},
	); err != nil {
		t.Fatalf("ValidateBundleWithOptions(external source) error = %v, want nil", err)
	}

	// Positive cases: matching agent_name and single-side / neither declarations must pass all entrypoints.
	cases := []struct {
		name        string
		sourceAgent string
		backupAgent string
	}{
		{name: "matching", sourceAgent: "agent-alpha", backupAgent: "agent-alpha"},
		{name: "source only", sourceAgent: "agent-alpha", backupAgent: ""},
		{name: "backup only", sourceAgent: "", backupAgent: "agent-beta"},
		{name: "neither", sourceAgent: "", backupAgent: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var srcAgentLine, bkAgentLine string
			if tc.sourceAgent != "" {
				srcAgentLine = "    agent_name: " + tc.sourceAgent + "\n"
			}
			if tc.backupAgent != "" {
				bkAgentLine = "    agent_name: " + tc.backupAgent + "\n"
			}
			doc := "version: 1\nrepositories:\n  - name: main\n    type: local\n    location: /srv/restic/main\n" +
				"sources:\n  - name: docs\n    paths: [/data/docs]\n" + srcAgentLine +
				"backups:\n  - name: docs-daily\n    repo_name: main\n    source_name: docs\n" + bkAgentLine

			b, err := declarative.ParseFile("ok.yaml", []byte(doc))
			if err != nil {
				t.Fatalf("ParseFile() error = %v", err)
			}
			if err := declarative.ValidateBundle(b); err != nil {
				t.Fatalf("ValidateBundle() error = %v", err)
			}
			if err := declarative.LintYAML(doc); err != nil {
				t.Fatalf("LintYAML() error = %v", err)
			}
			okDir := t.TempDir()
			okFile := filepath.Join(okDir, "ok.yaml")
			if err := os.WriteFile(okFile, []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := declarative.LintPaths([]string{okFile}); err != nil {
				t.Fatalf("LintPaths() error = %v", err)
			}
			formatted, err := declarative.FormatYAML(doc)
			if err != nil {
				t.Fatalf("FormatYAML() error = %v", err)
			}
			if _, err := declarative.FormatBundleYAML(b); err != nil {
				t.Fatalf("FormatBundleYAML() error = %v", err)
			}
			if _, err := declarative.FormatYAML(formatted); err != nil {
				t.Fatalf("FormatYAML(second pass) error = %v", err)
			}
		})
	}
}

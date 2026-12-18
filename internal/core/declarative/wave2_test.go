package declarative

import (
	"bytes"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/job"
)

func TestIssue96SingleEntityDocumentsRoundTripThroughFormatAndParse(t *testing.T) {
	specs := []struct {
		name string
		spec any
	}{
		{"repository", &RepositorySpec{Name: "r", Type: "local", Location: "/tmp/r", Password: "pw"}},
		{"source", &SourceSpec{Name: "s", Paths: []string{"/data/a"}, Excludes: []string{"*.tmp"}}},
		{"backup", &BackupSpec{Name: "b", RepoName: "r", SourceName: "s", Tags: []string{"daily"}, Retention: RetentionSpec{KeepLast: 7}, On: &job.JobOn{Cron: "0 2 * * *"}}},
		{"hook", &HookSpec{Name: "h", Enabled: true, HTTP: HookHTTPSpec{URL: "https://example.com/hook", Method: "POST", SecretHeader: "Authorization", SecretPrefix: "Bearer ", Secret: "secret"}}},
	}
	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			out, err := FormatSingleEntityYAML(tc.spec)
			if err != nil {
				t.Fatalf("FormatSingleEntityYAML() error = %v", err)
			}
			parsed, kind, err := ParseDocumentWithOptions("entity.yaml", out, ValidationOptions{})
			if err != nil {
				t.Fatalf("ParseDocumentWithOptions() error = %v\n%s", err, out)
			}
			if kind == "" || kind == EntityJobs {
				t.Fatalf("kind = %q, want single entity kind", kind)
			}
			if parsed == nil {
				t.Fatal("parsed bundle is nil")
			}
			formatted, err := FormatYAML(out)
			if err != nil {
				t.Fatalf("FormatYAML() error = %v\n%s", err, out)
			}
			if !bytes.Equal(formatted, out) {
				t.Fatalf("fmt not idempotent:\n--- got ---\n%s\n--- want ---\n%s", formatted, out)
			}
		})
	}
}

func TestIssue96ParseFilesWithOptionsMergesInMemoryFiles(t *testing.T) {
	files := []YAMLSource{
		{Path: "a.yaml", Content: []byte(`version: 1
repositories:
  - name: r
    type: local
    location: /tmp/r
`)},
		{Path: "b.yaml", Content: []byte(`version: 1
sources:
  - name: s
    paths: [/data]
jobs:
  - name: j
    steps:
      - id: check
        uses: check
        with:
          repo_name: r
`)},
	}
	bundle, err := ParseFilesWithOptions(files, ValidationOptions{
		Lookup: func(EntityKind, string) bool { return false },
	})
	if err != nil {
		t.Fatalf("ParseFilesWithOptions() error = %v", err)
	}
	if len(bundle.Repositories) != 1 || len(bundle.Sources) != 1 || len(bundle.Jobs) != 1 {
		t.Fatalf("bundle = %+v", bundle)
	}
	if bundle.Jobs[0].SourceLocation.File != "b.yaml" || bundle.Jobs[0].SourceLocation.Line != 6 {
		t.Fatalf("job location = %+v", bundle.Jobs[0].SourceLocation)
	}

	// Same-name declarations across files still fail with both locations.
	duplicate := []YAMLSource{
		{Path: "one.yaml", Content: files[0].Content},
		{Path: "two.yaml", Content: files[0].Content},
	}
	_, err = ParseFilesWithOptions(duplicate, ValidationOptions{Lookup: func(EntityKind, string) bool { return false }})
	if err == nil || !strings.Contains(err.Error(), "one.yaml:3") || !strings.Contains(err.Error(), "two.yaml:3") {
		t.Fatalf("duplicate error = %v", err)
	}
}

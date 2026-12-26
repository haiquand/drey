package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestYAMLBundleApplyBackupV014OptionsAndReversedChunkerOrder(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()

	// Register an active agent for the remote paths backup branch.
	if _, _, err := env.store.CreateAgent(ctx, store.CreateAgentParams{
		Name: "edge-yaml",
	}); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	primaryDir := filepath.Join(t.TempDir(), "primary")
	coldDir := filepath.Join(t.TempDir(), "cold")

	// Intentionally declare "cold" BEFORE "primary" to verify API bundle apply
	// topologically sorts copy_chunker_params_from dependencies.
	bundleYAML := `version: 1
repositories:
  - name: cold
    type: local
    location: ` + coldDir + `
    password: dst-password-1
    copy_chunker_params_from: primary
  - name: primary
    type: local
    location: ` + primaryDir + `
    password: src-password-1
sources:
  - name: docs
    paths:
      - ` + dataDir + `
backups:
  - name: local-opts
    repo_name: primary
    source_name: docs
    excludes: ["*.tmp"]
    iexcludes: ["*.BAK"]
    exclude_files: ["/etc/drey/exclude.txt"]
    exclude_caches: true
    exclude_if_present: [".nobackup"]
    exclude_larger_than: 100M
    one_file_system: true
    host: local-host
    compression: max
    skip_if_unchanged: true
    limit_upload: 1024
    limit_download: 2048
    read_concurrency: 8
    tags: ["v014"]
  - name: remote-opts
    repo_name: cold
    agent_name: edge-yaml
    paths: ["/srv/remote"]
    excludes: ["*.swp"]
    iexcludes: ["*.CACHE"]
    exclude_files: ["/etc/remote.excl"]
    exclude_caches: true
    exclude_if_present: ["CACHEDIR.TAG"]
    exclude_larger_than: 2G
    one_file_system: true
    host: remote-host
    compression: off
    skip_if_unchanged: true
    limit_upload: 512
    limit_download: 4096
    read_concurrency: 4
`
	rec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": bundleYAML})
	if rec.Code != http.StatusOK {
		t.Fatalf("yaml/apply status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	env.restic.mu.Lock()
	calls := append([]initCall(nil), env.restic.initCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("init calls = %d, want 2", len(calls))
	}
	if calls[0].repo.Location != primaryDir || calls[1].repo.Location != coldDir {
		t.Fatalf("init order = [%s, %s], want [%s, %s]", calls[0].repo.Location, calls[1].repo.Location, primaryDir, coldDir)
	}
	if calls[1].opts.CopyChunkerParamsFrom == nil || calls[1].opts.CopyChunkerParamsFrom.Location != primaryDir {
		t.Fatalf("cold CopyChunkerParamsFrom = %+v, want %s", calls[1].opts.CopyChunkerParamsFrom, primaryDir)
	}

	localBak, err := env.store.GetBackupByName(ctx, "local-opts")
	if err != nil {
		t.Fatal(err)
	}
	assertBackupV014Fields(t, localBak, backupV014Expect{
		excludes: []string{"*.tmp"}, iexcludes: []string{"*.BAK"},
		excludeFiles: []string{"/etc/drey/exclude.txt"}, excludeCaches: true,
		excludeIfPresent: []string{".nobackup"}, excludeLargerThan: "100M",
		oneFileSystem: true, host: "local-host", compression: "max",
		skipIfUnchanged: true, limitUpload: 1024, limitDownload: 2048, readConcurrency: 8,
	})

	remoteBak, err := env.store.GetBackupByName(ctx, "remote-opts")
	if err != nil {
		t.Fatal(err)
	}
	assertBackupV014Fields(t, remoteBak, backupV014Expect{
		excludes: []string{"*.swp"}, iexcludes: []string{"*.CACHE"},
		excludeFiles: []string{"/etc/remote.excl"}, excludeCaches: true,
		excludeIfPresent: []string{"CACHEDIR.TAG"}, excludeLargerThan: "2G",
		oneFileSystem: true, host: "remote-host", compression: "off",
		skipIfUnchanged: true, limitUpload: 512, limitDownload: 4096, readConcurrency: 4,
	})

	// Update existing backups via bundle apply.
	updateYAML := strings.Replace(bundleYAML, "compression: max", "compression: off", 1)
	updateYAML = strings.Replace(updateYAML, "limit_upload: 1024", "limit_upload: 256", 1)
	updateYAML = strings.Replace(updateYAML, "read_concurrency: 8", "read_concurrency: 2", 1)
	updRec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": updateYAML})
	if updRec.Code != http.StatusOK {
		t.Fatalf("yaml/apply(update) status = %d, want 200: %s", updRec.Code, updRec.Body.String())
	}
	localUpdated, err := env.store.GetBackupByName(ctx, "local-opts")
	if err != nil {
		t.Fatal(err)
	}
	if localUpdated.Compression != "off" || localUpdated.LimitUpload != 256 || localUpdated.ReadConcurrency != 2 {
		t.Fatalf("updated local-opts = %+v", localUpdated)
	}

	// Invalid option values return 400 without echoing sensitive values.
	const sentinel = "SECRET-BUNDLE-BAD"
	for _, tc := range []struct {
		name string
		line string
	}{
		{"invalid compression", "compression: " + sentinel},
		{"read_concurrency 33", "read_concurrency: 33"},
		{"limit_upload -1", "limit_upload: -1"},
		{"invalid exclude_larger_than", "exclude_larger_than: " + sentinel},
		{"exclude_files escape", `exclude_files: ["../` + sentinel + `"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badYAML := `version: 1
backups:
  - name: bad-bak
    repo_name: primary
    source_name: docs
    ` + tc.line + "\n"
			badRec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": badYAML})
			if badRec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", badRec.Code, badRec.Body.String())
			}
			if strings.Contains(badRec.Body.String(), sentinel) {
				t.Fatalf("response leaked sentinel %q: %s", sentinel, badRec.Body.String())
			}
		})
	}
}

func TestBackupYAMLExportImportRoundTripV014Options(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()

	repo := env.createRepositoryViaStore("primary", t.TempDir(), "pw1")
	src, err := env.store.CreateSource(ctx, store.CreateSourceParams{
		Name: "docs", Paths: []string{t.TempDir()},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent, _, err := env.store.CreateAgent(ctx, store.CreateAgentParams{
		Name: "edge-rt",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := backupV014Expect{
		excludes: []string{"*.tmp"}, iexcludes: []string{"*.BAK"},
		excludeFiles: []string{"/etc/excl"}, excludeCaches: true,
		excludeIfPresent: []string{".nobackup"}, excludeLargerThan: "100M",
		oneFileSystem: true, host: "rt-host", compression: "max",
		skipIfUnchanged: true, limitUpload: 512, limitDownload: 1024, readConcurrency: 6,
	}

	cases := []struct {
		name   string
		params store.CreateBackupParams
	}{
		{
			name: "source-bound",
			params: store.CreateBackupParams{
				Name: "rt-local", RepoID: repo.ID, SourceID: src.ID,
				Sources: src.Paths, Excludes: want.excludes, IExcludes: want.iexcludes,
				ExcludeFiles: want.excludeFiles, ExcludeCaches: want.excludeCaches,
				ExcludeIfPresent: want.excludeIfPresent, ExcludeLargerThan: want.excludeLargerThan,
				OneFileSystem: want.oneFileSystem, Host: want.host, Compression: want.compression,
				SkipIfUnchanged: want.skipIfUnchanged, LimitUpload: want.limitUpload,
				LimitDownload: want.limitDownload, ReadConcurrency: want.readConcurrency,
			},
		},
		{
			name: "remote-paths",
			params: store.CreateBackupParams{
				Name: "rt-remote", RepoID: repo.ID, AgentID: agent.ID,
				Sources: []string{"/srv/remote"}, Excludes: want.excludes, IExcludes: want.iexcludes,
				ExcludeFiles: want.excludeFiles, ExcludeCaches: want.excludeCaches,
				ExcludeIfPresent: want.excludeIfPresent, ExcludeLargerThan: want.excludeLargerThan,
				OneFileSystem: want.oneFileSystem, Host: want.host, Compression: want.compression,
				SkipIfUnchanged: want.skipIfUnchanged, LimitUpload: want.limitUpload,
				LimitDownload: want.limitDownload, ReadConcurrency: want.readConcurrency,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			created, err := env.store.CreateBackup(ctx, tc.params)
			if err != nil {
				t.Fatal(err)
			}
			expRec := env.request(http.MethodGet, "/api/v1/backups/"+created.ID+"/yaml", nil)
			if expRec.Code != http.StatusOK {
				t.Fatalf("export status = %d, want 200: %s", expRec.Code, expRec.Body.String())
			}
			var exported yamlDocumentResponse
			if err := json.Unmarshal(expRec.Body.Bytes(), &exported); err != nil {
				t.Fatalf("decode exported YAML response: %v", err)
			}
			renamed := strings.Replace(exported.YAML, "name: "+tc.params.Name, "name: "+tc.params.Name+"-copy", 1)

			impRec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": renamed})
			if impRec.Code != http.StatusCreated {
				t.Fatalf("import status = %d, want 201: %s\nyaml:\n%s", impRec.Code, impRec.Body.String(), renamed)
			}
			got, err := env.store.GetBackupByName(ctx, tc.params.Name+"-copy")
			if err != nil {
				t.Fatal(err)
			}
			assertBackupV014Fields(t, got, want)
		})
	}

	// Default compression "auto" is omitted on export and restored as "auto" on import.
	defBak, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "rt-default-comp", RepoID: repo.ID, SourceID: src.ID,
		Sources: src.Paths, Compression: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	defExp := env.request(http.MethodGet, "/api/v1/backups/"+defBak.ID+"/yaml", nil)
	if defExp.Code != http.StatusOK {
		t.Fatalf("export default status = %d, want 200: %s", defExp.Code, defExp.Body.String())
	}
	var defDoc yamlDocumentResponse
	if err := json.Unmarshal(defExp.Body.Bytes(), &defDoc); err != nil {
		t.Fatalf("decode exported default YAML response: %v", err)
	}
	if strings.Contains(defDoc.YAML, "compression:") {
		t.Fatalf("expected default compression auto to be omitted:\n%s", defDoc.YAML)
	}
	defImp := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{
		"yaml": strings.Replace(defDoc.YAML, "name: rt-default-comp", "name: rt-default-comp-copy", 1),
	})
	if defImp.Code != http.StatusCreated {
		t.Fatalf("import default status = %d, want 201: %s", defImp.Code, defImp.Body.String())
	}
	defGot, err := env.store.GetBackupByName(ctx, "rt-default-comp-copy")
	if err != nil {
		t.Fatal(err)
	}
	if defGot.Compression != "auto" {
		t.Fatalf("default compression round-trip = %q, want auto", defGot.Compression)
	}
}

type backupV014Expect struct {
	excludes          []string
	iexcludes         []string
	excludeFiles      []string
	excludeCaches     bool
	excludeIfPresent  []string
	excludeLargerThan string
	oneFileSystem     bool
	host              string
	compression       string
	skipIfUnchanged   bool
	limitUpload       int
	limitDownload     int
	readConcurrency   int
}

func assertBackupV014Fields(t *testing.T, got *store.Backup, want backupV014Expect) {
	t.Helper()
	if !slices.Equal(got.Excludes, want.excludes) ||
		!slices.Equal(got.IExcludes, want.iexcludes) ||
		!slices.Equal(got.ExcludeFiles, want.excludeFiles) ||
		got.ExcludeCaches != want.excludeCaches ||
		!slices.Equal(got.ExcludeIfPresent, want.excludeIfPresent) ||
		got.ExcludeLargerThan != want.excludeLargerThan ||
		got.OneFileSystem != want.oneFileSystem ||
		got.Host != want.host ||
		got.Compression != want.compression ||
		got.SkipIfUnchanged != want.skipIfUnchanged ||
		got.LimitUpload != want.limitUpload ||
		got.LimitDownload != want.limitDownload ||
		got.ReadConcurrency != want.readConcurrency {
		t.Fatalf("backup %q fields mismatch:\ngot:  %+v\nwant: %+v", got.Name, got, want)
	}
}

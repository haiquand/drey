package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/store"
)

func TestDeclarativeLocalRepositoryLocationChangeRejectedWithoutSideEffects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		path       string
		buildBody  func(t *testing.T, repoName, newLocation string) map[string]any
		wantSource bool
	}{
		{
			name: "repos yaml",
			path: "/api/v1/repos/yaml",
			buildBody: func(t *testing.T, repoName, newLocation string) map[string]any {
				t.Helper()
				spec := declarative.RepositorySpec{
					Name: repoName, Type: "local", Location: newLocation, Password: "new-pass",
				}
				doc, err := declarative.FormatRepositoryYAML(&spec)
				if err != nil {
					t.Fatalf("FormatRepositoryYAML() error = %v", err)
				}
				return map[string]any{"yaml": string(doc)}
			},
		},
		{
			name:       "yaml apply",
			path:       "/api/v1/yaml/apply",
			wantSource: true,
			buildBody: func(t *testing.T, repoName, newLocation string) map[string]any {
				t.Helper()
				bundle, err := declarative.FormatBundleYAML(&declarative.Bundle{
					Version: 1,
					Repositories: []declarative.RepositorySpec{{
						Name: repoName, Type: "local", Location: newLocation, Password: "new-pass",
					}},
					Sources: []declarative.SourceSpec{{
						Name: "should-not-exist", Paths: []string{"/data/should-not-exist"},
					}},
				})
				if err != nil {
					t.Fatalf("FormatBundleYAML() error = %v", err)
				}
				return map[string]any{"yaml": string(bundle)}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			ctx := context.Background()
			const repoName = "locked-local"
			oldLocation := filepath.Join(t.TempDir(), "existing-local")
			if err := os.MkdirAll(oldLocation, 0o750); err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(oldLocation, "data.txt")
			if err := os.WriteFile(sentinel, []byte("keep existing repository data"), 0o640); err != nil {
				t.Fatal(err)
			}
			existing, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
				Name: repoName, Type: store.RepoTypeLocal, Location: oldLocation,
				Origin: store.RepoOriginAttach, Password: []byte("existing-pass"),
			})
			if err != nil {
				t.Fatalf("CreateRepository() error = %v", err)
			}
			originalCiphertext := append([]byte(nil), existing.Password...)
			originalUpdatedAt := existing.UpdatedAt
			newLocation := filepath.Join(t.TempDir(), "moved-local")

			rec := env.request(http.MethodPost, tc.path, tc.buildBody(t, repoName, newLocation))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("POST %s status = %d, want 400: %s", tc.path, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "local repository location cannot be changed") {
				t.Fatalf("POST %s error = %s, want immutable location message", tc.path, rec.Body.String())
			}

			initCalls, verifyCalls, snapshotCalls, backupCalls := env.restic.counts()
			env.restic.mu.Lock()
			keyPasswdCalls := len(env.restic.keyPasswdCalls)
			env.restic.mu.Unlock()
			if initCalls != 0 || verifyCalls != 0 || snapshotCalls != 0 || backupCalls != 0 || keyPasswdCalls != 0 {
				t.Fatalf("rejected move side effects: init=%d verify=%d snapshots=%d backup=%d key_passwd=%d",
					initCalls, verifyCalls, snapshotCalls, backupCalls, keyPasswdCalls)
			}

			repos, err := env.store.ListRepositories(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(repos) != 1 {
				t.Fatalf("repositories after rejected move = %d, want 1", len(repos))
			}
			stored := repos[0]
			if stored.ID != existing.ID || stored.Name != existing.Name || stored.Location != oldLocation ||
				stored.ManagedBy != existing.ManagedBy || !bytes.Equal(stored.Password, originalCiphertext) ||
				!stored.UpdatedAt.Equal(originalUpdatedAt) {
				t.Fatalf("rejected move mutated repository: %+v", stored)
			}
			if content, err := os.ReadFile(sentinel); err != nil || string(content) != "keep existing repository data" {
				t.Fatalf("existing repository data changed: content=%q err=%v", content, err)
			}
			if _, err := os.Stat(newLocation); !os.IsNotExist(err) {
				t.Fatalf("new repository path was touched: stat err=%v", err)
			}
			if tc.wantSource {
				if _, err := env.store.GetSourceByName(ctx, "should-not-exist"); err == nil {
					t.Fatal("rejected apply created a source from the bundle")
				} else if !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("GetSourceByName() error = %v", err)
				}
			}
		})
	}
}

func TestDeclarativeLocalRepositorySameNormalizedLocationAllowed(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	location := filepath.Join(t.TempDir(), "existing-restic")
	if err := os.MkdirAll(location, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(location, "config"), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	existing, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "same-local", Type: store.RepoTypeLocal, Location: location,
		Origin: store.RepoOriginAttach, Password: []byte("existing-pass"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ambiguous := strings.ReplaceAll(location, "/", "//") + "/"
	spec := declarative.RepositorySpec{Name: existing.Name, Type: "local", Location: ambiguous}
	doc, err := declarative.FormatRepositoryYAML(&spec)
	if err != nil {
		t.Fatal(err)
	}
	rec := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": string(doc)})
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("same normalized local location status = %d, want success: %s", rec.Code, rec.Body.String())
	}
	stored, err := env.store.GetRepository(ctx, existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Location != location {
		t.Fatalf("same normalized local location changed stored value: %q -> %q", location, stored.Location)
	}
	if ambiguous == location {
		t.Fatal("test fixture did not produce an alternate normalized spelling")
	}
}

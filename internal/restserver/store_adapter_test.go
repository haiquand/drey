package restserver

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	raw := make([]byte, secret.KeySize)
	for i := range raw {
		raw[i] = byte(0x2a + i)
	}
	key, err := secret.NewKey(raw)
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	path := filepath.Join(t.TempDir(), "drey.db")
	s, err := store.Open(context.Background(), path, store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("store.Close() error = %v", err)
		}
	})
	return s
}

func createTestRepository(t *testing.T, s *store.Store, name, location string) *store.Repository {
	t.Helper()
	repository, err := s.CreateRepository(context.Background(), store.CreateRepositoryParams{
		Name:     name,
		Type:     store.RepoTypeLocal,
		Location: location,
		Origin:   store.RepoOriginInit,
		Password: []byte("restic-repository-password"),
	})
	if err != nil {
		t.Fatalf("CreateRepository(%q) error = %v", name, err)
	}
	return repository
}

func createTestToken(t *testing.T, s *store.Store, repoID, name string, appendOnly bool) string {
	t.Helper()
	_, plaintext, err := s.CreateRepoToken(context.Background(), repoID, name, appendOnly)
	if err != nil {
		t.Fatalf("CreateRepoToken(%q) error = %v", name, err)
	}
	return plaintext
}

func TestStoreAdapterAuthenticate(t *testing.T) {
	s := openTestStore(t)
	adapter := NewStoreAdapter(s)
	ctx := context.Background()
	repository := createTestRepository(t, s, testRepoName, t.TempDir())

	readWrite := createTestToken(t, s, repository.ID, "agent-rw", false)
	appendOnly := createTestToken(t, s, repository.ID, "agent-append", true)
	revoked := createTestToken(t, s, repository.ID, "agent-revoked", false)

	tokens, err := s.ListRepoTokens(ctx, repository.ID)
	if err != nil {
		t.Fatalf("ListRepoTokens() error = %v", err)
	}
	for _, token := range tokens {
		if token.Name == "agent-revoked" {
			if err := s.RevokeRepoToken(ctx, token.ID); err != nil {
				t.Fatalf("RevokeRepoToken() error = %v", err)
			}
		}
	}

	tests := []struct {
		name       string
		password   string
		appendOnly bool
	}{
		{name: "read-write token", password: readWrite, appendOnly: false},
		{name: "append-only token", password: appendOnly, appendOnly: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			principal, err := adapter.Authenticate(ctx, Credentials{Username: "agent", Password: tc.password})
			if err != nil {
				t.Fatalf("Authenticate() error = %v", err)
			}
			if principal.RepoID != repository.ID {
				t.Fatalf("RepoID = %q, want %q", principal.RepoID, repository.ID)
			}
			if principal.TokenID == "" {
				t.Fatal("TokenID must be set")
			}
			if principal.AppendOnly != tc.appendOnly {
				t.Fatalf("AppendOnly = %t, want %t", principal.AppendOnly, tc.appendOnly)
			}
		})
	}

	failures := map[string]string{
		"empty password":  "",
		"whitespace only": "   ",
		"unknown token":   "drey_" + strings.Repeat("a", 43),
		"revoked token":   revoked,
	}
	for name, password := range failures {
		t.Run(name, func(t *testing.T) {
			principal, err := adapter.Authenticate(ctx, Credentials{Password: password})
			if !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("Authenticate() error = %v, want ErrUnauthenticated", err)
			}
			if principal != nil {
				t.Fatalf("Authenticate() = %+v, want nil principal", principal)
			}
			if err != nil && strings.Contains(err.Error(), password) && password != "" {
				t.Fatalf("error leaks the token: %q", err)
			}
		})
	}
}

func TestStoreAdapterLookupRepository(t *testing.T) {
	s := openTestStore(t)
	adapter := NewStoreAdapter(s)
	ctx := context.Background()
	location := t.TempDir()
	repository := createTestRepository(t, s, testRepoName, location)

	t.Run("existing", func(t *testing.T) {
		got, err := adapter.LookupRepository(ctx, testRepoName)
		if err != nil {
			t.Fatalf("LookupRepository() error = %v", err)
		}
		if got.ID != repository.ID || got.Name != testRepoName {
			t.Fatalf("LookupRepository() = %+v, want id %q name %q", got, repository.ID, testRepoName)
		}
		if got.Type != RepoTypeLocal {
			t.Fatalf("Type = %q, want %q", got.Type, RepoTypeLocal)
		}
		if got.Location != location {
			t.Fatalf("Location = %q, want %q", got.Location, location)
		}
	})

	t.Run("missing", func(t *testing.T) {
		got, err := adapter.LookupRepository(ctx, "does-not-exist")
		if !errors.Is(err, ErrRepositoryNotFound) {
			t.Fatalf("LookupRepository() error = %v, want ErrRepositoryNotFound", err)
		}
		if got != nil {
			t.Fatalf("LookupRepository() = %+v, want nil", got)
		}
	})

	t.Run("rest type is still described", func(t *testing.T) {
		remote, err := s.CreateRepository(ctx, store.CreateRepositoryParams{
			Name:     "remote",
			Type:     store.RepoTypeREST,
			Location: "https://restic.example.com/drey/",
			Origin:   store.RepoOriginAttach,
			Password: []byte("remote-password"),
		})
		if err != nil {
			t.Fatalf("CreateRepository(rest) error = %v", err)
		}
		got, err := adapter.LookupRepository(ctx, "remote")
		if err != nil {
			t.Fatalf("LookupRepository(remote) error = %v", err)
		}
		if got.ID != remote.ID || got.Type != RepoTypeREST {
			t.Fatalf("LookupRepository(remote) = %+v, want type %q", got, RepoTypeREST)
		}
	})
}

func TestStoreAdapterErrorsDoNotLeakTokens(t *testing.T) {
	s := openTestStore(t)
	adapter := NewStoreAdapter(s)
	ctx := context.Background()
	repository := createTestRepository(t, s, testRepoName, t.TempDir())
	plaintext := createTestToken(t, s, repository.ID, "agent", false)

	if _, err := adapter.Authenticate(ctx, Credentials{Password: plaintext + "x"}); err == nil {
		t.Fatal("Authenticate(mutated token) error = nil, want error")
	} else if strings.Contains(err.Error(), plaintext) {
		t.Fatalf("error leaks the token: %q", err)
	}

	// A successful authentication must not put the token into the principal.
	principal, err := adapter.Authenticate(ctx, Credentials{Password: plaintext})
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	rendered := strings.Join([]string{principal.TokenID, principal.RepoID}, " ")
	if strings.Contains(rendered, plaintext) || strings.Contains(rendered, plaintext[:len(tokenSchemePrefix)]) {
		t.Fatalf("principal exposes token material: %q", rendered)
	}
}

// tokenSchemePrefix mirrors the "drey_" prefix of generated tokens without
// importing the store's unexported constant.
const tokenSchemePrefix = "drey_"

package api

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func fsTreeURL(path string, includeFiles bool) string {
	query := url.Values{}
	if path != "" {
		query.Set("path", path)
	}
	if includeFiles {
		query.Set("include_files", "true")
	}
	if encoded := query.Encode(); encoded != "" {
		return "/api/v1/fs/tree?" + encoded
	}
	return "/api/v1/fs/tree"
}

func TestFSTreeListsChildrenSortedAndCappedBehavior(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "b-dir"), 0o750); err != nil {
		t.Fatalf("mkdir b-dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "a-dir", "nested"), 0o750); err != nil {
		t.Fatalf("mkdir a-dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "a-file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	env := newTestEnv(t, func(cfg *Config) { cfg.BrowseRoots = []string{root} })

	// Default path resolves to the first browse root; files stay hidden.
	dirsOnly := env.request(http.MethodGet, "/api/v1/fs/tree", nil)
	if dirsOnly.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", dirsOnly.Code, dirsOnly.Body.String())
	}
	var body fsTreeResponse
	decodeBody(t, dirsOnly, &body)
	if body.Path != root {
		t.Fatalf("path = %q, want %q", body.Path, root)
	}
	if len(body.Entries) != 2 {
		t.Fatalf("entries = %+v, want two directories", body.Entries)
	}
	if body.Entries[0].Name != "a-dir" || !body.Entries[0].IsDir || !body.Entries[0].HasChildren ||
		body.Entries[0].Path != filepath.Join(root, "a-dir") {
		t.Fatalf("entries[0] = %+v", body.Entries[0])
	}
	if body.Entries[1].Name != "b-dir" || !body.Entries[1].IsDir || body.Entries[1].HasChildren {
		t.Fatalf("entries[1] = %+v", body.Entries[1])
	}
	if body.Truncated {
		t.Fatal("truncated = true, want false")
	}

	// include_files adds files after directories.
	withFiles := env.request(http.MethodGet, fsTreeURL(root, true), nil)
	if withFiles.Code != http.StatusOK {
		t.Fatalf("include_files status = %d: %s", withFiles.Code, withFiles.Body.String())
	}
	var withFilesBody fsTreeResponse
	decodeBody(t, withFiles, &withFilesBody)
	if len(withFilesBody.Entries) != 3 {
		t.Fatalf("entries = %+v, want 3", withFilesBody.Entries)
	}
	last := withFilesBody.Entries[2]
	if last.Name != "a-file.txt" || last.IsDir || last.HasChildren {
		t.Fatalf("file entry = %+v", last)
	}

	// Credentials are required once the owner account is initialized.
	protected := newTestEnv(t, func(cfg *Config) {
		cfg.BrowseRoots = []string{root}
	})
	ownerToken := protected.initializeOwner(t)
	if got := protected.request(http.MethodGet, fsTreeURL(root, false), nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("unauthenticated fs/tree status = %d, want 401", got)
	}
	if got := protected.requestWithToken(http.MethodGet, fsTreeURL(root, false), ownerToken).Code; got != http.StatusOK {
		t.Fatalf("authenticated fs/tree status = %d, want 200", got)
	}
}

func TestFSTreeRejectsEscapesAndInvalidPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	escapeLink := filepath.Join(root, "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "missing-target"), filepath.Join(root, "broken")); err != nil {
		t.Fatalf("symlink broken: %v", err)
	}

	env := newTestEnv(t, func(cfg *Config) { cfg.BrowseRoots = []string{root} })

	if got := env.request(http.MethodGet, fsTreeURL(outside, true), nil).Code; got != http.StatusForbidden {
		t.Fatalf("outside root status = %d, want 403", got)
	}
	if got := env.request(http.MethodGet, fsTreeURL(escapeLink, true), nil).Code; got != http.StatusForbidden {
		t.Fatalf("symlink escape status = %d, want 403", got)
	}
	if got := env.request(http.MethodGet, fsTreeURL(root+"/../"+filepath.Base(outside), true), nil).Code; got != http.StatusBadRequest {
		t.Fatalf("traversal status = %d, want 400", got)
	}
	if got := env.request(http.MethodGet, fsTreeURL("relative", false), nil).Code; got != http.StatusBadRequest {
		t.Fatalf("relative status = %d, want 400", got)
	}
	if got := env.request(http.MethodGet, fsTreeURL(filepath.Join(root, "missing"), false), nil).Code; got != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", got)
	}

	// Escaping and broken symlinks are omitted from the listing.
	rec := env.request(http.MethodGet, fsTreeURL(root, true), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("root status = %d: %s", rec.Code, rec.Body.String())
	}
	var body fsTreeResponse
	decodeBody(t, rec, &body)
	if len(body.Entries) != 0 {
		t.Fatalf("entries = %+v, want escaping/broken symlinks omitted", body.Entries)
	}
}

func TestFSTreeCapsAt500Entries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for i := 0; i < 505; i++ {
		name := filepath.Join(root, "file-"+string(rune('a'+i%26))+string(rune('a'+(i/26)%26))+string(rune('a'+i/26/26)))
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	env := newTestEnv(t, func(cfg *Config) { cfg.BrowseRoots = []string{root} })
	rec := env.request(http.MethodGet, fsTreeURL(root, true), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body fsTreeResponse
	decodeBody(t, rec, &body)
	if len(body.Entries) != maxFSTreeEntries {
		t.Fatalf("entries = %d, want %d", len(body.Entries), maxFSTreeEntries)
	}
	if !body.Truncated {
		t.Fatal("truncated = false, want true")
	}
}

func TestFSTreeDefaultSourceDir(t *testing.T) {
	t.Parallel()

	t.Run("unset browse roots uses existing default_source_dir", func(t *testing.T) {
		defaultDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(defaultDir, "photos"), 0o750); err != nil {
			t.Fatal(err)
		}
		env := newTestEnv(t, func(cfg *Config) { cfg.DefaultSourceDir = defaultDir })
		rec := env.request(http.MethodGet, "/api/v1/fs/tree", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var body fsTreeResponse
		decodeBody(t, rec, &body)
		if body.Path != defaultDir {
			t.Fatalf("path = %q, want %q", body.Path, defaultDir)
		}
		if len(body.Entries) != 1 || body.Entries[0].Name != "photos" {
			t.Fatalf("entries = %+v, want [photos]", body.Entries)
		}
	})

	t.Run("unset browse roots falls back to slash when default_source_dir unavailable", func(t *testing.T) {
		base := t.TempDir()
		regularFile := filepath.Join(base, "file.txt")
		if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		brokenLink := filepath.Join(base, "broken")
		if err := os.Symlink(filepath.Join(base, "nope"), brokenLink); err != nil {
			t.Fatal(err)
		}
		for _, candidate := range []string{filepath.Join(base, "missing"), regularFile, brokenLink} {
			env := newTestEnv(t, func(cfg *Config) { cfg.DefaultSourceDir = candidate })
			rec := env.request(http.MethodGet, "/api/v1/fs/tree", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("candidate %q status = %d: %s", candidate, rec.Code, rec.Body.String())
			}
			var body fsTreeResponse
			decodeBody(t, rec, &body)
			if body.Path != "/" {
				t.Fatalf("candidate %q path = %q, want /", candidate, body.Path)
			}
		}
	})

	t.Run("browse roots whitelist cannot be bypassed by default_source_dir", func(t *testing.T) {
		rootA := t.TempDir()
		rootB := t.TempDir()
		outside := t.TempDir()
		escapeLink := filepath.Join(rootA, "escape")
		if err := os.Symlink(outside, escapeLink); err != nil {
			t.Fatal(err)
		}

		// Outside browse roots: default falls back to rootA, explicit access is 403.
		env := newTestEnv(t, func(cfg *Config) {
			cfg.BrowseRoots = []string{rootA}
			cfg.DefaultSourceDir = rootB
		})
		rec := env.request(http.MethodGet, "/api/v1/fs/tree", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var body fsTreeResponse
		decodeBody(t, rec, &body)
		if body.Path != rootA {
			t.Fatalf("path = %q, want %q", body.Path, rootA)
		}
		if got := env.request(http.MethodGet, fsTreeURL(rootB, false), nil).Code; got != http.StatusForbidden {
			t.Fatalf("explicit outside default_source_dir status = %d, want 403", got)
		}

		// Symlink inside rootA pointing outside: falls back to rootA.
		envEscape := newTestEnv(t, func(cfg *Config) {
			cfg.BrowseRoots = []string{rootA}
			cfg.DefaultSourceDir = escapeLink
		})
		recEscape := envEscape.request(http.MethodGet, "/api/v1/fs/tree", nil)
		if recEscape.Code != http.StatusOK {
			t.Fatalf("escape status = %d: %s", recEscape.Code, recEscape.Body.String())
		}
		decodeBody(t, recEscape, &body)
		if body.Path != rootA {
			t.Fatalf("escape path = %q, want %q", body.Path, rootA)
		}

		// Inside browse roots: default starts at rootB.
		envInside := newTestEnv(t, func(cfg *Config) {
			cfg.BrowseRoots = []string{rootA, rootB}
			cfg.DefaultSourceDir = rootB
		})
		recInside := envInside.request(http.MethodGet, "/api/v1/fs/tree", nil)
		if recInside.Code != http.StatusOK {
			t.Fatalf("inside status = %d: %s", recInside.Code, recInside.Body.String())
		}
		decodeBody(t, recInside, &body)
		if body.Path != rootB {
			t.Fatalf("inside path = %q, want %q", body.Path, rootB)
		}

		// Missing directory inside rootA: falls back to rootA.
		envMissing := newTestEnv(t, func(cfg *Config) {
			cfg.BrowseRoots = []string{rootA}
			cfg.DefaultSourceDir = filepath.Join(rootA, "missing")
		})
		recMissing := envMissing.request(http.MethodGet, "/api/v1/fs/tree", nil)
		if recMissing.Code != http.StatusOK {
			t.Fatalf("missing inside status = %d: %s", recMissing.Code, recMissing.Body.String())
		}
		decodeBody(t, recMissing, &body)
		if body.Path != rootA {
			t.Fatalf("missing inside path = %q, want %q", body.Path, rootA)
		}
	})

	t.Run("NormalizeDefaultSourceDir validation", func(t *testing.T) {
		for _, bad := range []string{"sources", "/sources/../etc", "/sources\x00x"} {
			if _, err := NormalizeDefaultSourceDir(bad); err == nil {
				t.Fatalf("NormalizeDefaultSourceDir(%q) error = nil, want error", bad)
			}
		}
	})
}

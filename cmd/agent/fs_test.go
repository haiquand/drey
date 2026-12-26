package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/agentproto"
)

func TestListDirReadOnlySortingAndCap(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "b-dir"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "A-dir", "child"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "z-file.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "A-dir"), filepath.Join(root, "internal-link")); err != nil {
		t.Fatal(err)
	}

	dirsOnly := listDir(context.Background(), agentproto.ListDirRequestPayload{
		ReqID: "req-dirs", Path: root,
	})
	if dirsOnly.Error != "" || dirsOnly.ErrorCode != "" {
		t.Fatalf("unexpected error: %+v", dirsOnly)
	}
	if dirsOnly.Path != filepath.Clean(root) || dirsOnly.Truncated {
		t.Fatalf("dirsOnly metadata = %+v", dirsOnly)
	}
	if len(dirsOnly.Entries) != 2 {
		t.Fatalf("dirsOnly entries = %+v, want 2 (files and symlinks excluded)", dirsOnly.Entries)
	}
	if dirsOnly.Entries[0].Name != "A-dir" || !dirsOnly.Entries[0].IsDir || !dirsOnly.Entries[0].HasChildren {
		t.Fatalf("entries[0] = %+v", dirsOnly.Entries[0])
	}
	if dirsOnly.Entries[1].Name != "b-dir" || !dirsOnly.Entries[1].IsDir || dirsOnly.Entries[1].HasChildren {
		t.Fatalf("entries[1] = %+v", dirsOnly.Entries[1])
	}

	withFiles := listDir(context.Background(), agentproto.ListDirRequestPayload{
		ReqID: "req-files", Path: root, IncludeFiles: true,
	})
	if withFiles.Error != "" || len(withFiles.Entries) != 3 {
		t.Fatalf("withFiles = %+v, want 3 entries", withFiles)
	}
	fileEntry := withFiles.Entries[2]
	if fileEntry.Name != "z-file.txt" || fileEntry.IsDir || fileEntry.Size == nil || *fileEntry.Size != 5 {
		t.Fatalf("file entry = %+v, want z-file.txt size 5", fileEntry)
	}
}

func TestListDirRejectsInvalidAndMapsErrorsWithoutPathLeak(t *testing.T) {
	t.Parallel()
	secretRoot := filepath.Join(t.TempDir(), "super-secret-dir")
	filePath := filepath.Join(t.TempDir(), "not-a-dir.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		path     string
		wantCode string
	}{
		{name: "relative", path: "super-secret-rel", wantCode: "invalid_path"},
		{name: "traversal", path: "/tmp/super-secret/../etc", wantCode: "invalid_path"},
		{name: "control", path: "/tmp/super-secret\x00dir", wantCode: "invalid_path"},
		{name: "missing", path: secretRoot, wantCode: "not_found"},
		{name: "not_directory", path: filePath, wantCode: "not_directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := listDir(context.Background(), agentproto.ListDirRequestPayload{
				ReqID: "req-" + tc.name, Path: tc.path,
			})
			if resp.ErrorCode != tc.wantCode || resp.Error == "" {
				t.Fatalf("resp = %+v, want code %q", resp, tc.wantCode)
			}
			if strings.Contains(resp.Error, "super-secret") || strings.Contains(resp.Error, tc.path) {
				t.Fatalf("error leaked raw path: %q", resp.Error)
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	timedOut := listDir(ctx, agentproto.ListDirRequestPayload{ReqID: "req-timeout", Path: t.TempDir()})
	if timedOut.ErrorCode != "timeout" {
		t.Fatalf("canceled listDir code = %q, want timeout", timedOut.ErrorCode)
	}
}

func TestListDirCapsAt500Entries(t *testing.T) {
	t.Parallel()
	// Directory with 505 valid files exceeds maxListDirEntries: response is
	// capped at 500, marked truncated, and sorted across the collected subset.
	root := t.TempDir()
	for i := 0; i < 505; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f-%04d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	resp := listDir(context.Background(), agentproto.ListDirRequestPayload{
		ReqID: "req-cap", Path: root, IncludeFiles: true,
	})
	if resp.Error != "" {
		t.Fatalf("unexpected error: %+v", resp)
	}
	if len(resp.Entries) != maxListDirEntries || !resp.Truncated {
		t.Fatalf("len=%d truncated=%v, want %d and true", len(resp.Entries), resp.Truncated, maxListDirEntries)
	}
	for i := 1; i < len(resp.Entries); i++ {
		if strings.ToLower(resp.Entries[i-1].Name) > strings.ToLower(resp.Entries[i].Name) {
			t.Fatalf("entries not sorted at %d: %q > %q", i, resp.Entries[i-1].Name, resp.Entries[i].Name)
		}
	}
}

func TestListDirExactCapNotTruncatedWithFilteredEntries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for i := 0; i < maxListDirEntries; i++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("d-%04d", i)), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	// Extra symlinks and files must not trigger Truncated when IncludeFiles is false.
	if err := os.WriteFile(filepath.Join(root, "ignored.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "loop-link")); err != nil {
		t.Fatal(err)
	}

	exact := listDir(context.Background(), agentproto.ListDirRequestPayload{
		ReqID: "req-exact", Path: root, IncludeFiles: false,
	})
	if exact.Error != "" {
		t.Fatalf("unexpected error: %+v", exact)
	}
	if len(exact.Entries) != maxListDirEntries || exact.Truncated {
		t.Fatalf("exact cap: len=%d truncated=%v, want %d and false", len(exact.Entries), exact.Truncated, maxListDirEntries)
	}

	// Adding one more matching entry (the regular file when IncludeFiles=true)
	// must flip Truncated to true while keeping length at maxListDirEntries.
	over := listDir(context.Background(), agentproto.ListDirRequestPayload{
		ReqID: "req-over", Path: root, IncludeFiles: true,
	})
	if over.Error != "" {
		t.Fatalf("unexpected error: %+v", over)
	}
	if len(over.Entries) != maxListDirEntries || !over.Truncated {
		t.Fatalf("over cap: len=%d truncated=%v, want %d and true", len(over.Entries), over.Truncated, maxListDirEntries)
	}
}

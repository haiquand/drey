package core

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestLsParsesNodes(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	nodes, err := runner.Ls(testContext(t), fakeRepo("fake://ls-ok"), LsOptions{
		RunID:      "run-ls",
		SnapshotID: "snap-1",
	})
	if err != nil {
		t.Fatalf("Ls() error = %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("Ls() nodes = %d, want 2: %+v", len(nodes), nodes)
	}
	file := nodes[0]
	if file.Name != "a.txt" || file.Type != "file" || file.Path != "/data/a.txt" {
		t.Fatalf("file node = %+v", file)
	}
	if file.Size != 6 || file.Mode != 420 || file.UID != 1000 || file.GID != 1000 {
		t.Fatalf("file metadata = %+v", file)
	}
	if file.MTime.IsZero() {
		t.Fatal("file mtime must be parsed")
	}
	dir := nodes[1]
	if dir.Name != "sub" || dir.Type != "dir" || dir.Path != "/data/sub" {
		t.Fatalf("dir node = %+v", dir)
	}
}

func TestLsValidation(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	repo := fakeRepo("fake://ls-ok")
	tests := map[string]LsOptions{
		"empty snapshot":   {},
		"blank snapshot":   {SnapshotID: "   "},
		"snapshot NUL":     {SnapshotID: "snap\x00id"},
		"snapshot control": {SnapshotID: "snap\nid"},
		"snapshot traversal": {
			SnapshotID: "snap/../other",
		},
		"path control": {SnapshotID: "snap-1", Path: "/data/\x00secret"},
		"path traversal": {
			SnapshotID: "snap-1",
			Path:       "/data/../etc/passwd",
		},
		"path backslash traversal": {
			SnapshotID: "snap-1",
			Path:       `/data\..\etc\passwd`,
		},
		"blank path": {SnapshotID: "snap-1", Path: "   "},
	}
	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := runner.Ls(testContext(t), repo, opts); err == nil {
				t.Fatalf("Ls(%+v) error = nil, want validation failure", opts)
			} else if strings.Contains(err.Error(), fakeResticPassword) {
				t.Fatalf("validation error leaked password: %v", err)
			}
		})
	}
}

func TestLsRejectsMalformedJSON(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	if _, err := runner.Ls(testContext(t), fakeRepo("fake://ls-bad-json"), LsOptions{SnapshotID: "snap-1"}); err == nil {
		t.Fatal("Ls() error = nil, want parse failure")
	} else if !strings.Contains(err.Error(), "parse restic JSON") {
		t.Fatalf("Ls() error = %v, want parse failure", err)
	}
}

func TestLsContextCancellation(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := runner.Ls(ctx, fakeRepo("fake://ls-cancel"), LsOptions{SnapshotID: "snap-1"})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Ls() error = %v, want context deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Ls() did not return after context cancellation")
	}
}

func TestLsRedactsPasswordFromError(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	_, err := runner.Ls(testContext(t), fakeRepo("fake://ls-fatal"), LsOptions{SnapshotID: "snap-1"})
	if err == nil {
		t.Fatal("Ls() error = nil, want failure")
	}
	if strings.Contains(err.Error(), fakeResticPassword) {
		t.Fatalf("Ls() error leaked password: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("Ls() error did not redact password: %v", err)
	}
}

func TestDumpStreamsToWriter(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	var dst bytes.Buffer
	err := runner.Dump(testContext(t), fakeRepo("fake://dump-ok"), DumpOptions{
		RunID:      "run-dump",
		SnapshotID: "snap-1",
		FilePath:   "/data/a.txt",
	}, &dst)
	if err != nil {
		t.Fatalf("Dump() error = %v", err)
	}
	if dst.String() != "dumped-content" {
		t.Fatalf("Dump() output = %q, want dumped-content", dst.String())
	}
}

func TestDumpValidation(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	repo := fakeRepo("fake://dump-ok")
	tests := map[string]DumpOptions{
		"empty snapshot":   {},
		"blank snapshot":   {SnapshotID: "  ", FilePath: "/data/a.txt"},
		"snapshot NUL":     {SnapshotID: "snap\x00id", FilePath: "/data/a.txt"},
		"snapshot control": {SnapshotID: "snap\nid", FilePath: "/data/a.txt"},
		"snapshot traversal": {
			SnapshotID: "snap/../other",
			FilePath:   "/data/a.txt",
		},
		"empty file path":   {SnapshotID: "snap-1"},
		"blank file path":   {SnapshotID: "snap-1", FilePath: "   "},
		"file path control": {SnapshotID: "snap-1", FilePath: "/data/\x00secret"},
		"file path traversal": {
			SnapshotID: "snap-1",
			FilePath:   "/data/../etc/passwd",
		},
		"file path backslash traversal": {
			SnapshotID: "snap-1",
			FilePath:   `/data\..\etc\passwd`,
		},
	}
	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			var dst bytes.Buffer
			if err := runner.Dump(testContext(t), repo, opts, &dst); err == nil {
				t.Fatalf("Dump(%+v) error = nil, want validation failure", opts)
			}
		})
	}
	if err := runner.Dump(testContext(t), repo, DumpOptions{SnapshotID: "snap-1", FilePath: "/data/a.txt"}, nil); err == nil {
		t.Fatal("Dump(nil writer) error = nil, want validation failure")
	}
}

func TestDumpContextCancellation(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	var dst bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- runner.Dump(ctx, fakeRepo("fake://dump-cancel"), DumpOptions{
			SnapshotID: "snap-1",
			FilePath:   "/data/a.txt",
		}, &dst)
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Dump() error = %v, want context deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Dump() did not return after context cancellation")
	}
}

func TestDumpRedactsPasswordFromError(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	var dst bytes.Buffer
	err := runner.Dump(testContext(t), fakeRepo("fake://dump-fatal"), DumpOptions{
		SnapshotID: "snap-1",
		FilePath:   "/data/a.txt",
	}, &dst)
	if err == nil {
		t.Fatal("Dump() error = nil, want failure")
	}
	if strings.Contains(err.Error(), fakeResticPassword) {
		t.Fatalf("Dump() error leaked password: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("Dump() error did not redact password: %v", err)
	}
}

func TestDumpStderrCaptureIsBounded(t *testing.T) {
	t.Parallel()
	buf := &boundedBuffer{max: 8}
	payload := []byte("0123456789abcdef")
	n, err := buf.Write(payload)
	if err != nil {
		t.Fatalf("boundedBuffer.Write() error = %v", err)
	}
	if n != len(payload) {
		t.Fatalf("boundedBuffer.Write() = %d, want %d", n, len(payload))
	}
	if got, want := buf.String(), "01234567\n[stderr truncated]"; got != want {
		t.Fatalf("boundedBuffer.String() = %q, want %q", got, want)
	}
}

func TestDumpDirectoryUsesZipArchive(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	var dst bytes.Buffer
	err := runner.Dump(testContext(t), fakeRepo("fake://dump-zip"), DumpOptions{
		RunID:      "run-dump-zip",
		SnapshotID: "snap-1",
		FilePath:   "/data",
		Archive:    "zip",
	}, &dst)
	if err != nil {
		t.Fatalf("Dump(archive zip) error = %v", err)
	}
	if dst.String() != "zip-content" {
		t.Fatalf("Dump(archive zip) output = %q", dst.String())
	}

	dst.Reset()
	if err := runner.DumpDirectory(testContext(t), fakeRepo("fake://dump-zip"), DumpOptions{
		RunID:      "run-dump-dir",
		SnapshotID: "snap-1",
		FilePath:   "/",
	}, &dst); err != nil {
		t.Fatalf("DumpDirectory() error = %v", err)
	}
	if dst.String() != "zip-content" {
		t.Fatalf("DumpDirectory() output = %q", dst.String())
	}
}

func TestDumpRejectsUnsupportedArchive(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	var dst bytes.Buffer
	err := runner.Dump(testContext(t), fakeRepo("fake://dump-zip"), DumpOptions{
		SnapshotID: "snap-1",
		FilePath:   "/data",
		Archive:    "tar",
	}, &dst)
	if err == nil || !strings.Contains(err.Error(), "unsupported archive") {
		t.Fatalf("Dump(archive tar) error = %v, want unsupported archive", err)
	}
}

package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
)

// TreeNode is one entry from `restic ls --json`.
type TreeNode struct {
	Name  string    `json:"name"`
	Type  string    `json:"type"`
	Path  string    `json:"path"`
	Size  int64     `json:"size,omitempty"`
	Mode  uint32    `json:"mode,omitempty"`
	MTime time.Time `json:"mtime,omitempty"`
	UID   int       `json:"uid,omitempty"`
	GID   int       `json:"gid,omitempty"`
}

// LsOptions controls Runner.Ls.
type LsOptions struct {
	RunID      string
	SnapshotID string
	Path       string
}

// DumpOptions controls Runner.Dump. Archive is set to "zip" (or IsDirectory is
// true) to stream a directory as an archive instead of a single file.
type DumpOptions struct {
	RunID       string
	SnapshotID  string
	FilePath    string
	Archive     string
	IsDirectory bool
}

const maxDumpStderrBytes = 64 << 10

type lsMessage struct {
	StructType string    `json:"struct_type"`
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	Mode       uint32    `json:"mode"`
	MTime      time.Time `json:"mtime"`
	UID        int       `json:"uid"`
	GID        int       `json:"gid"`
}

// Ls lists the nodes in a snapshot, optionally filtered to one path.
func (r *Runner) Ls(ctx context.Context, repo Repository, opts LsOptions) ([]TreeNode, error) {
	if err := validateRepository(repo); err != nil {
		return nil, err
	}
	snapshotID, err := validateSnapshotID(opts.SnapshotID)
	if err != nil {
		return nil, err
	}
	path, err := validateOptionalSnapshotPath("ls path", opts.Path)
	if err != nil {
		return nil, err
	}

	runID, release, err := r.startRun(ctx, repo, OperationLs, opts.RunID, false)
	if err != nil {
		return nil, err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"ls", "--json", "--", snapshotID}
	if path != "" {
		args = append(args, path)
	}
	cmd, trace := r.newCommand(ctx, repo, args)
	stdout, stderr, waitErr := runCaptured(cmd, trace)
	status, code, runErr := classifyCommand(ctx, OperationLs, waitErr, stderr, secrets...)

	result := &CommandResult{
		RunID:     runID,
		Operation: OperationLs,
		Status:    status,
		ExitCode:  code,
		Output:    sanitizeSecrets(strings.TrimSpace(stderr), secrets...),
		Warnings:  warningsFromStderr(stderr, secrets...),
	}
	var nodes []TreeNode
	if runErr == nil {
		nodes, runErr = parseLsNodes(stdout)
		if runErr != nil {
			result.Status = StatusFailed
		}
	}
	runErr = sanitizeError(runErr, secrets...)
	r.finishRun(repo, result, "", runErr)
	return nodes, runErr
}

// DumpDirectory streams a directory from a snapshot as a zip archive.
func (r *Runner) DumpDirectory(ctx context.Context, repo Repository, opts DumpOptions, dst io.Writer) error {
	opts.IsDirectory = true
	if strings.TrimSpace(opts.Archive) == "" {
		opts.Archive = "zip"
	}
	return r.Dump(ctx, repo, opts, dst)
}

// Dump streams a file, or an archived directory, from a snapshot directly into
// dst. Archives use `restic dump --archive zip -- <snapshot> <path>`; the `--`
// separator is kept so a path can never be interpreted as a restic flag.
func (r *Runner) Dump(ctx context.Context, repo Repository, opts DumpOptions, dst io.Writer) error {
	if err := validateRepository(repo); err != nil {
		return err
	}
	snapshotID, err := validateSnapshotID(opts.SnapshotID)
	if err != nil {
		return err
	}
	filePath, err := validateRequiredSnapshotPath("dump file path", opts.FilePath)
	if err != nil {
		return err
	}
	archive := strings.TrimSpace(opts.Archive)
	if opts.IsDirectory && archive == "" {
		archive = "zip"
	}
	if archive != "" && archive != "zip" {
		return fmt.Errorf("dump: unsupported archive format %q (only zip is supported)", archive)
	}
	if dst == nil {
		return fmt.Errorf("dump: destination writer is required")
	}

	runID, release, err := r.startRun(ctx, repo, OperationDump, opts.RunID, false)
	if err != nil {
		return err
	}
	defer release()

	secrets := r.secretValues(repo)
	args := []string{"dump"}
	if archive != "" {
		args = append(args, "--archive", archive)
	}
	args = append(args, "--", snapshotID, filePath)
	cmd, trace := r.newCommand(ctx, repo, args)
	cmd.Stdout = dst
	stderr := &boundedBuffer{max: maxDumpStderrBytes}
	cmd.Stderr = stderr

	waitErr := cmd.Run()
	trace.Done(cmd, waitErr)
	status, code, runErr := classifyCommand(ctx, OperationDump, waitErr, stderr.String(), secrets...)
	runErr = sanitizeError(runErr, secrets...)
	result := &CommandResult{
		RunID:     runID,
		Operation: OperationDump,
		Status:    status,
		ExitCode:  code,
		Output:    sanitizeSecrets(stderr.String(), secrets...),
		Warnings:  warningsFromStderr(stderr.String(), secrets...),
	}
	r.finishRun(repo, result, "", runErr)
	return runErr
}

func parseLsNodes(output string) ([]TreeNode, error) {
	nodes := make([]TreeNode, 0)
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 64*1024), maxJSONLineBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg lsMessage
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			return nil, fmt.Errorf("ls: parse restic JSON: %w", err)
		}
		if msg.StructType != "node" {
			continue
		}
		nodes = append(nodes, TreeNode{
			Name:  msg.Name,
			Type:  msg.Type,
			Path:  msg.Path,
			Size:  msg.Size,
			Mode:  msg.Mode,
			MTime: msg.MTime,
			UID:   msg.UID,
			GID:   msg.GID,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("ls: read restic output: %w", err)
	}
	return nodes, nil
}

func validateSnapshotID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("snapshot ID is required")
	}
	if err := validateNoControlCharacters("snapshot ID", value); err != nil {
		return "", err
	}
	if hasDotDotSegment(value) {
		return "", fmt.Errorf("snapshot ID must not contain '..' traversal segments")
	}
	return value, nil
}

func validateOptionalSnapshotPath(kind, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s must not be blank", kind)
	}
	if err := validateNoControlCharacters(kind, value); err != nil {
		return "", err
	}
	if hasDotDotSegment(value) {
		return "", fmt.Errorf("%s must not contain '..' traversal segments", kind)
	}
	return value, nil
}

func validateRequiredSnapshotPath(kind, value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s is required", kind)
	}
	if err := validateNoControlCharacters(kind, value); err != nil {
		return "", err
	}
	if hasDotDotSegment(value) {
		return "", fmt.Errorf("%s must not contain '..' traversal segments", kind)
	}
	return value, nil
}

func validateNoControlCharacters(kind, value string) error {
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s must not contain NUL or control characters", kind)
		}
	}
	return nil
}

func hasDotDotSegment(value string) bool {
	for _, segment := range strings.FieldsFunc(value, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if segment == ".." {
			return true
		}
	}
	return false
}

// boundedBuffer keeps only the first max bytes and still reports the full write
// length to the child process, so restic never blocks on a full stderr pipe.
type boundedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	original := len(p)
	remaining := b.max - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return original, nil
	}
	if len(p) > remaining {
		b.truncated = true
		p = p[:remaining]
	}
	_, _ = b.buf.Write(p)
	return original, nil
}

func (b *boundedBuffer) String() string {
	if b == nil {
		return ""
	}
	if b.truncated {
		return b.buf.String() + "\n[stderr truncated]"
	}
	return b.buf.String()
}

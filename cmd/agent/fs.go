package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
)

const (
	// maxListDirEntries aligns with the server's /api/v1/fs/tree entry cap.
	maxListDirEntries = 500
	// listDirBatchSize bounds how many raw directory names are fetched per Readdirnames call.
	listDirBatchSize = 256
	// defaultListDirTimeout bounds a single remote directory listing request.
	defaultListDirTimeout = 10 * time.Second
	// maxListDirPathLen rejects oversized path inputs.
	maxListDirPathLen = 4096
)

// listDir performs a strictly read-only directory listing. It never opens
// regular files or reads file contents, rejects non-absolute paths, control
// characters and ".." segments, and omits symlinks so traversal cannot escape
// or loop. Error messages never echo raw paths or sensitive host details.
func listDir(ctx context.Context, req agentproto.ListDirRequestPayload) agentproto.ListDirResponsePayload {
	resp := agentproto.ListDirResponsePayload{
		ReqID:   req.ReqID,
		Entries: []agentproto.DirEntry{},
	}
	if ctx != nil && ctx.Err() != nil {
		resp.ErrorCode = "timeout"
		resp.Error = "directory listing timed out"
		return resp
	}
	clean, err := validateAgentListDirPath(req.Path)
	if err != nil {
		resp.ErrorCode = "invalid_path"
		resp.Error = "invalid directory path"
		return resp
	}
	realPath, err := filepath.EvalSymlinks(clean)
	if err != nil {
		code, msg := classifyListDirError(ctx, err)
		resp.ErrorCode = code
		resp.Error = msg
		return resp
	}
	realPath = filepath.Clean(realPath)
	info, err := os.Stat(realPath)
	if err != nil {
		code, msg := classifyListDirError(ctx, err)
		resp.ErrorCode = code
		resp.Error = msg
		return resp
	}
	if !info.IsDir() {
		resp.ErrorCode = "not_directory"
		resp.Error = "path is not a directory"
		return resp
	}
	handle, err := os.Open(realPath)
	if err != nil {
		code, msg := classifyListDirError(ctx, err)
		resp.ErrorCode = code
		resp.Error = msg
		return resp
	}
	defer func() { _ = handle.Close() }()

	// Stream directory names in bounded batches so very large directories do not
	// allocate unbounded slices or block past ctx deadline before truncation.
	// When more than maxListDirEntries matching entries exist, only the first
	// maxListDirEntries collected entries are sorted and returned with Truncated=true.
	out := make([]agentproto.DirEntry, 0, min(maxListDirEntries, listDirBatchSize))
	truncated := false
	done := false
	for !done {
		if ctx != nil && ctx.Err() != nil {
			resp.Entries = nil
			resp.ErrorCode = "timeout"
			resp.Error = "directory listing timed out"
			return resp
		}
		names, readErr := handle.Readdirnames(listDirBatchSize)
		if ctx != nil && ctx.Err() != nil {
			resp.Entries = nil
			resp.ErrorCode = "timeout"
			resp.Error = "directory listing timed out"
			return resp
		}
		for _, name := range names {
			if ctx != nil && ctx.Err() != nil {
				resp.Entries = nil
				resp.ErrorCode = "timeout"
				resp.Error = "directory listing timed out"
				return resp
			}
			childReal := filepath.Join(realPath, name)
			entryInfo, infoErr := os.Lstat(childReal)
			if infoErr != nil {
				continue
			}
			// Never follow symlinks inside listings: skipping prevents escapes and
			// symlink loops without probing external targets.
			if entryInfo.Mode()&os.ModeSymlink != 0 {
				continue
			}
			isDir := entryInfo.IsDir()
			if !isDir && !req.IncludeFiles {
				continue
			}
			if !isDir && !entryInfo.Mode().IsRegular() {
				continue
			}
			if len(out) >= maxListDirEntries {
				truncated = true
				done = true
				break
			}
			childDisplay := filepath.Join(clean, name)
			hasChildren := false
			var size *int64
			if isDir {
				hasChildren = agentDirHasChildren(childReal)
			} else {
				fileSize := entryInfo.Size()
				size = &fileSize
			}
			out = append(out, agentproto.DirEntry{
				Name:        name,
				Path:        childDisplay,
				IsDir:       isDir,
				HasChildren: hasChildren,
				Size:        size,
			})
		}
		if done {
			break
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			code, msg := classifyListDirError(ctx, readErr)
			resp.Entries = nil
			resp.ErrorCode = code
			resp.Error = msg
			return resp
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		left, right := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if left != right {
			return left < right
		}
		return out[i].Name < out[j].Name
	})

	resp.Path = clean
	resp.Entries = out
	resp.Truncated = truncated
	return resp
}

func validateAgentListDirPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty path")
	}
	if len(trimmed) > maxListDirPathLen {
		return "", errors.New("path too long")
	}
	for i := 0; i < len(trimmed); i++ {
		if b := trimmed[i]; b < 0x20 || b == 0x7f {
			return "", errors.New("control character in path")
		}
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", errors.New("parent traversal in path")
		}
	}
	if !filepath.IsAbs(trimmed) {
		return "", errors.New("path must be absolute")
	}
	return filepath.Clean(trimmed), nil
}

func classifyListDirError(ctx context.Context, err error) (string, string) {
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timeout", "directory listing timed out"
	}
	if errors.Is(err, os.ErrNotExist) {
		return "not_found", "path does not exist"
	}
	if os.IsPermission(err) {
		return "permission_denied", "directory is not readable"
	}
	return "read_failed", "cannot read directory"
}

func agentDirHasChildren(dir string) bool {
	handle, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer func() { _ = handle.Close() }()
	names, err := handle.Readdirnames(1)
	if err != nil {
		return false
	}
	return len(names) > 0
}

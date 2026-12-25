package main

import (
	"context"
	"errors"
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
	entries, err := os.ReadDir(realPath)
	if err != nil {
		code, msg := classifyListDirError(ctx, err)
		resp.ErrorCode = code
		resp.Error = msg
		return resp
	}

	out := make([]agentproto.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if ctx != nil && ctx.Err() != nil {
			resp.Entries = nil
			resp.ErrorCode = "timeout"
			resp.Error = "directory listing timed out"
			return resp
		}
		// Never follow symlinks inside listings: skipping prevents escapes and
		// symlink loops without probing external targets.
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		isDir := entry.IsDir()
		if !isDir && !req.IncludeFiles {
			continue
		}
		childDisplay := filepath.Join(clean, name)
		childReal := filepath.Join(realPath, name)
		hasChildren := false
		var size *int64
		if isDir {
			hasChildren = agentDirHasChildren(childReal)
		} else {
			entryInfo, infoErr := entry.Info()
			if infoErr != nil || !entryInfo.Mode().IsRegular() {
				continue
			}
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

	truncated := false
	if len(out) > maxListDirEntries {
		out = out[:maxListDirEntries]
		truncated = true
	}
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

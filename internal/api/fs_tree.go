package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

const (
	// EnvDefaultSourceDir optionally sets the default starting directory for
	// GET /api/v1/fs/tree when no path query parameter is given (and is exposed
	// by GET /api/v1/state). Empty defaults to "/".
	EnvDefaultSourceDir = "DREY_DEFAULT_SOURCE_DIR"
	// maxFSTreeEntries caps one directory listing response.
	maxFSTreeEntries = 500
	// defaultBrowseRoot is the fallback when DREY_BROWSE_ROOTS is unset.
	defaultBrowseRoot = "/"
)

type fsTreeInput struct {
	Path         string `query:"path" doc:"Directory to browse (defaults to default_source_dir when allowed and available, otherwise / or the first allowed root)"`
	IncludeFiles bool   `query:"include_files" doc:"Include regular files in the listing"`
}

type fsTreeEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsDir       bool   `json:"is_dir"`
	HasChildren bool   `json:"has_children"`
	Size        *int64 `json:"size,omitempty"`
}

type fsTreeResponse struct {
	Path      string        `json:"path"`
	Entries   []fsTreeEntry `json:"entries"`
	Truncated bool          `json:"truncated"`
}

type fsTreeOutput struct{ Body fsTreeResponse }

// errPathsRequired is a local sentinel used by source validation.
var errPathsRequired = fmt.Errorf("paths must contain at least one path")

// NormalizeDefaultSourceDir validates and cleans DREY_DEFAULT_SOURCE_DIR. An
// empty value defaults to "/".
func NormalizeDefaultSourceDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultBrowseRoot, nil
	}
	return validateLocalPath(EnvDefaultSourceDir, trimmed)
}

func normalizeBrowseRoots(roots []string) ([]string, []string, bool, error) {
	cleaned := make([]string, 0, len(roots))
	real := make([]string, 0, len(roots))
	for _, root := range roots {
		trimmed := strings.TrimSpace(root)
		if trimmed == "" {
			continue
		}
		if hasControlChars(trimmed) {
			return nil, nil, false, fmt.Errorf("browse root must not contain control characters")
		}
		if !filepath.IsAbs(trimmed) {
			return nil, nil, false, fmt.Errorf("browse root %q must be an absolute path", trimmed)
		}
		if hasParentSegment(trimmed) {
			return nil, nil, false, fmt.Errorf("browse root %q must not contain \"..\" segments", trimmed)
		}
		rootClean := filepath.Clean(trimmed)
		rootReal := rootClean
		if resolved, err := filepath.EvalSymlinks(rootClean); err == nil {
			rootReal = resolved
		}
		cleaned = append(cleaned, rootClean)
		real = append(real, filepath.Clean(rootReal))
	}
	if len(cleaned) == 0 {
		return []string{defaultBrowseRoot}, []string{defaultBrowseRoot}, false, nil
	}
	return cleaned, real, true, nil
}

func (s *Server) registerFSOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "browseFilesystemTree",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/fs/tree",
		Summary:     "Browse server directories (read-only, admin only)",
		Tags:        []string{"filesystem"},
	}, s.browseFilesystemTree)
}

func (s *Server) browseFilesystemTree(_ context.Context, in *fsTreeInput) (*fsTreeOutput, error) {
	displayPath, realPath, err := s.resolveBrowsePath(in.Path)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(realPath)
	if err != nil {
		if os.IsPermission(err) {
			return nil, huma.Error403Forbidden("directory is not readable")
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, huma.Error404NotFound("path does not exist")
		}
		return nil, huma.Error400BadRequest("cannot read directory")
	}

	out := make([]fsTreeEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		childDisplay := filepath.Join(displayPath, name)
		childReal := filepath.Join(realPath, name)

		resolvedChild, err := filepath.EvalSymlinks(childReal)
		if err != nil {
			// Broken symlinks and targets that vanished between ReadDir and
			// EvalSymlinks are omitted instead of failing the whole listing.
			continue
		}
		resolvedChild = filepath.Clean(resolvedChild)
		if !pathWithinAny(s.browseRootsReal, resolvedChild) {
			// Never expose or follow a symlink escaping the configured roots.
			continue
		}
		info, err := os.Stat(resolvedChild)
		if err != nil {
			continue
		}
		isDir := info.IsDir()
		if !isDir && !in.IncludeFiles {
			continue
		}
		hasChildren := false
		var size *int64
		if isDir {
			hasChildren = directoryHasChildren(resolvedChild)
		} else if info.Mode().IsRegular() {
			fileSize := info.Size()
			size = &fileSize
		}
		out = append(out, fsTreeEntry{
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
	if len(out) > maxFSTreeEntries {
		out = out[:maxFSTreeEntries]
		truncated = true
	}
	return &fsTreeOutput{Body: fsTreeResponse{
		Path:      displayPath,
		Entries:   out,
		Truncated: truncated,
	}}, nil
}

// isUsableBrowseDir reports whether candidate exists, resolves to a readable
// directory, and (when checkWhitelist is true) stays within browseRoots and
// browseRootsReal.
func (s *Server) isUsableBrowseDir(candidate string, checkWhitelist bool) (string, string, bool) {
	clean := filepath.Clean(candidate)
	if checkWhitelist && !pathWithinAny(s.browseRoots, clean) {
		return "", "", false
	}
	realPath, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", "", false
	}
	realPath = filepath.Clean(realPath)
	if checkWhitelist && !pathWithinAny(s.browseRootsReal, realPath) {
		return "", "", false
	}
	info, err := os.Stat(realPath)
	if err != nil || !info.IsDir() {
		return "", "", false
	}
	handle, err := os.Open(realPath)
	if err != nil {
		return "", "", false
	}
	_ = handle.Close()
	return clean, realPath, true
}

// resolveBrowsePath validates a requested directory against the configured
// allowlist, resolving symlinks before reading anything.
func (s *Server) resolveBrowsePath(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if s.browseRootsExplicit {
			if s.defaultSourceDir != "" {
				if clean, realPath, ok := s.isUsableBrowseDir(s.defaultSourceDir, true); ok {
					return clean, realPath, nil
				}
			}
			trimmed = s.browseRoots[0]
		} else {
			if s.defaultSourceDir != "" && s.defaultSourceDir != defaultBrowseRoot {
				if clean, realPath, ok := s.isUsableBrowseDir(s.defaultSourceDir, false); ok {
					return clean, realPath, nil
				}
			}
			trimmed = defaultBrowseRoot
		}
	}
	if hasControlChars(trimmed) {
		return "", "", huma.Error400BadRequest("path must not contain control characters")
	}
	if !filepath.IsAbs(trimmed) {
		return "", "", huma.Error400BadRequest("path must be an absolute path")
	}
	if hasParentSegment(trimmed) {
		return "", "", huma.Error400BadRequest("path must not contain \"..\" segments")
	}
	clean := filepath.Clean(trimmed)
	if !pathWithinAny(s.browseRoots, clean) {
		return "", "", huma.Error403Forbidden("path is outside the allowed browse roots")
	}
	realPath, err := filepath.EvalSymlinks(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", huma.Error404NotFound("path does not exist")
		}
		if os.IsPermission(err) {
			return "", "", huma.Error403Forbidden("path is not accessible")
		}
		return "", "", huma.Error400BadRequest("cannot resolve path")
	}
	realPath = filepath.Clean(realPath)
	if !pathWithinAny(s.browseRootsReal, realPath) {
		return "", "", huma.Error403Forbidden("path resolves outside the allowed browse roots")
	}
	info, err := os.Stat(realPath)
	if err != nil {
		if os.IsPermission(err) {
			return "", "", huma.Error403Forbidden("path is not accessible")
		}
		return "", "", huma.Error400BadRequest("cannot inspect path")
	}
	if !info.IsDir() {
		return "", "", huma.Error400BadRequest("path is not a directory")
	}
	return clean, realPath, nil
}

func pathWithinAny(roots []string, candidate string) bool {
	candidate = filepath.Clean(candidate)
	for _, root := range roots {
		if pathWithinRoot(root, candidate) {
			return true
		}
	}
	return false
}

func pathWithinRoot(root, candidate string) bool {
	root = filepath.Clean(root)
	if root == candidate {
		return true
	}
	if root == string(filepath.Separator) {
		return filepath.IsAbs(candidate)
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func directoryHasChildren(dir string) bool {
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

package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/haiquand/drey/internal/core/declarative"
)

// resolveScanPath confines one scan_paths entry strictly inside workDir,
// rejecting absolute paths, ".." traversal and symlink escapes.
func resolveScanPath(realRoot, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: scan path must not be empty", ErrValidation)
	}
	if hasControlChars(trimmed) {
		return "", fmt.Errorf("%w: scan path must not contain control characters", ErrValidation)
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) ||
		filepath.VolumeName(trimmed) != "" {
		return "", fmt.Errorf("%w: scan path %q must be relative to the repository root", ErrValidation, trimmed)
	}
	for _, segment := range strings.Split(strings.ReplaceAll(trimmed, `\`, "/"), "/") {
		if segment == ".." {
			return "", fmt.Errorf("%w: scan path %q must not contain \"..\" segments", ErrValidation, trimmed)
		}
	}
	clean := filepath.Clean(filepath.FromSlash(trimmed))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: scan path %q escapes the repository root", ErrValidation, trimmed)
	}
	candidate := filepath.Join(realRoot, clean)
	if !pathWithinRoot(realRoot, candidate, true) {
		return "", fmt.Errorf("%w: scan path %q escapes the repository root", ErrValidation, trimmed)
	}
	if _, err := os.Stat(candidate); err != nil {
		return "", fmt.Errorf("%w: scan path %q: %v", ErrValidation, trimmed, err)
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("%w: scan path %q could not be resolved", ErrValidation, trimmed)
	}
	if !pathWithinRoot(realRoot, resolved, true) {
		return "", fmt.Errorf("%w: scan path %q escapes the repository root via symlink", ErrValidation, trimmed)
	}
	return resolved, nil
}

// scanBundle discovers, confines, preprocesses (whole-file SOPS) and parses all
// YAML files under workDir using the shared declarative 4-stage pipeline.
func scanBundle(ctx context.Context, workDir string, scanPaths []string, opts declarative.ValidationOptions) (*declarative.Bundle, error) {
	absRoot, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve workspace root: %v", ErrValidation, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve workspace root symlinks: %v", ErrValidation, err)
	}
	if len(scanPaths) == 0 {
		scanPaths = []string{"."}
	}
	resolvedPaths := make([]string, 0, len(scanPaths))
	for _, raw := range scanPaths {
		resolved, err := resolveScanPath(realRoot, raw)
		if err != nil {
			return nil, err
		}
		resolvedPaths = append(resolvedPaths, resolved)
	}
	files, err := declarative.DiscoverFiles(realRoot, resolvedPaths)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	sources := make([]declarative.YAMLSource, 0, len(files))
	for _, file := range files {
		resolved, err := filepath.EvalSymlinks(file)
		if err != nil {
			return nil, fmt.Errorf("%w: discovered file could not be resolved", ErrValidation)
		}
		if !pathWithinRoot(realRoot, resolved, false) {
			return nil, fmt.Errorf("%w: discovered file %q escapes the repository root via symlink", ErrValidation, filepath.Base(file))
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return nil, fmt.Errorf("%w: read %s: %v", ErrValidation, filepath.Base(file), err)
		}
		if opts.FilePreprocessor != nil {
			data, err = opts.FilePreprocessor(ctx, resolved, data)
			if err != nil {
				return nil, fmt.Errorf("%s: %v", filepath.Base(file), err)
			}
		}
		rel, relErr := filepath.Rel(realRoot, file)
		if relErr != nil {
			rel = filepath.Base(file)
		}
		sources = append(sources, declarative.YAMLSource{
			Path:    filepath.ToSlash(rel),
			Content: data,
		})
	}
	parseOpts := opts
	parseOpts.FilePreprocessor = nil
	return declarative.ParseFilesWithOptions(sources, parseOpts)
}

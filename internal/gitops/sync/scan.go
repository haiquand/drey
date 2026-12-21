package sync

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/gitops/sops"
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
// YAML files under workDir using the shared declarative 4-stage pipeline. It
// also returns the relative paths of whole-file SOPS documents and every
// decrypted scalar value so callers can redact plans and diagnostics.
func scanBundle(ctx context.Context, workDir string, scanPaths []string, opts declarative.ValidationOptions) (*declarative.Bundle, map[string]bool, []string, error) {
	absRoot, err := filepath.Abs(workDir)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: resolve workspace root: %v", ErrValidation, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: resolve workspace root symlinks: %v", ErrValidation, err)
	}
	if len(scanPaths) == 0 {
		scanPaths = []string{"."}
	}
	resolvedPaths := make([]string, 0, len(scanPaths))
	for _, raw := range scanPaths {
		resolved, err := resolveScanPath(realRoot, raw)
		if err != nil {
			return nil, nil, nil, err
		}
		resolvedPaths = append(resolvedPaths, resolved)
	}
	files, err := declarative.DiscoverFiles(realRoot, resolvedPaths)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	sopsFiles := make(map[string]bool)
	var decryptedScalars []string
	sources := make([]declarative.YAMLSource, 0, len(files))
	for _, file := range files {
		resolved, err := filepath.EvalSymlinks(file)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%w: discovered file could not be resolved", ErrValidation)
		}
		if !pathWithinRoot(realRoot, resolved, false) {
			return nil, nil, nil, fmt.Errorf("%w: discovered file %q escapes the repository root via symlink", ErrValidation, filepath.Base(file))
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%w: read %s: %v", ErrValidation, filepath.Base(file), err)
		}
		isSOPS := sops.IsSOPSYAML(data)
		if opts.FilePreprocessor != nil {
			data, err = opts.FilePreprocessor(ctx, resolved, data)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("%s: %v", filepath.Base(file), err)
			}
		}
		rel, relErr := filepath.Rel(realRoot, file)
		if relErr != nil {
			rel = filepath.Base(file)
		}
		relPath := filepath.ToSlash(rel)
		if isSOPS {
			sopsFiles[relPath] = true
			decryptedScalars = append(decryptedScalars, collectYAMLScalars(data)...)
		}
		sources = append(sources, declarative.YAMLSource{
			Path:    relPath,
			Content: data,
		})
	}
	parseOpts := opts
	parseOpts.FilePreprocessor = nil
	bundle, err := declarative.ParseFilesWithOptions(sources, parseOpts)
	if err != nil {
		return nil, nil, nil, err
	}
	return bundle, sopsFiles, decryptedScalars, nil
}

// collectYAMLScalars walks a decrypted YAML document and returns every scalar
// value so the plan redactor can scrub them from diagnostics and diff output.
func collectYAMLScalars(src []byte) []string {
	decoder := yaml.NewDecoder(bytes.NewReader(src))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	var walk func(*yaml.Node)
	walk = func(node *yaml.Node) {
		if node == nil {
			return
		}
		if node.Kind == yaml.ScalarNode {
			value := node.Value
			if strings.TrimSpace(value) != "" && node.Tag != "!!null" {
				if _, dup := seen[value]; !dup {
					seen[value] = struct{}{}
					out = append(out, value)
				}
			}
			return
		}
		for _, child := range node.Content {
			walk(child)
		}
	}
	walk(&document)
	return out
}

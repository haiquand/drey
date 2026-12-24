package declarative

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func isYAMLFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".yaml" || ext == ".yml"
}

// DiscoverFiles discovers YAML files in deterministic lexicographical order.
// When scanPaths is empty, root (default ".") is scanned recursively. Any
// provided scanPaths entry may be either a file or a directory. Hidden
// directories and dot-prefixed hidden files are skipped during directory
// walks, along with .git/ and node_modules/. Explicitly passed file paths are
// always honored.
func DiscoverFiles(root string, scanPaths []string) ([]string, error) {
	if len(scanPaths) == 0 {
		if strings.TrimSpace(root) == "" {
			root = "."
		}
		scanPaths = []string{root}
	}
	seen := make(map[string]struct{})
	files := make([]string, 0)
	add := func(path string) error {
		key := filepath.Clean(path)
		if abs, err := filepath.Abs(path); err == nil {
			key = abs
		}
		if _, duplicate := seen[key]; duplicate {
			return nil
		}
		seen[key] = struct{}{}
		files = append(files, path)
		return nil
	}
	for _, rawPath := range scanPaths {
		if strings.TrimSpace(rawPath) == "" {
			continue
		}
		info, err := os.Stat(rawPath)
		if err != nil {
			return nil, fmt.Errorf("%s: %w: discover YAML files: %v", rawPath, ErrInvalidBundle, err)
		}
		if !info.IsDir() {
			if !isYAMLFile(rawPath) {
				return nil, fmt.Errorf("%s: %w: not a .yaml or .yml file", rawPath, ErrInvalidBundle)
			}
			if err := ensureContainedSymlink(filepath.Dir(rawPath), rawPath); err != nil {
				return nil, err
			}
			if err := add(rawPath); err != nil {
				return nil, err
			}
			continue
		}
		realRoot, err := filepath.EvalSymlinks(rawPath)
		if err != nil {
			return nil, fmt.Errorf("%s: %w: resolve scan root: %v", rawPath, ErrInvalidBundle, err)
		}
		err = filepath.WalkDir(rawPath, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if path == rawPath {
					return nil
				}
				name := entry.Name()
				if name == ".git" || name == "node_modules" || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(entry.Name(), ".") {
				return nil
			}
			if isYAMLFile(path) {
				if err := ensureContainedSymlink(realRoot, path); err != nil {
					return err
				}
				return add(path)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w: scan directory: %v", rawPath, ErrInvalidBundle, err)
		}
	}
	sort.Slice(files, func(i, j int) bool {
		return filepath.ToSlash(files[i]) < filepath.ToSlash(files[j])
	})
	return files, nil
}

// ensureContainedSymlink resolves candidate with EvalSymlinks and rejects it
// when the resolved target escapes root. This stops a symlinked YAML file
// inside a scan tree from reading outside the repository/bundle directory.
func ensureContainedSymlink(root, candidate string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("%s: %w: resolve scan root: %v", root, ErrInvalidBundle, err)
	}
	realCandidate, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return fmt.Errorf("%s: %w: resolve discovered file: %v", candidate, ErrInvalidBundle, err)
	}
	absRoot, err := filepath.Abs(realRoot)
	if err != nil {
		return fmt.Errorf("%s: %w: resolve scan root: %v", root, ErrInvalidBundle, err)
	}
	absCandidate, err := filepath.Abs(realCandidate)
	if err != nil {
		return fmt.Errorf("%s: %w: resolve discovered file: %v", candidate, ErrInvalidBundle, err)
	}
	rel, err := filepath.Rel(filepath.Clean(absRoot), filepath.Clean(absCandidate))
	if err != nil || filepath.IsAbs(rel) || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s: %w: discovered file escapes the scan root via symlink", candidate, ErrInvalidBundle)
	}
	return nil
}

// ScanPaths runs the full four-stage pipeline over the supplied files and/or
// directories and returns the merged, globally validated Bundle.
func ScanPaths(scanPaths []string) (*Bundle, error) {
	return ScanPathsWithOptions(scanPaths, ValidationOptions{})
}

// ScanPathsWithOptions is ScanPaths with explicit validation options.
func ScanPathsWithOptions(scanPaths []string, opts ValidationOptions) (*Bundle, error) {
	files, err := DiscoverFiles(".", scanPaths)
	if err != nil {
		return nil, err
	}
	return processFiles(files, opts)
}

// ScanDir scans root recursively (default ".") and returns the merged Bundle.
func ScanDir(root string) (*Bundle, error) {
	return ScanDirWithOptions(root, ValidationOptions{})
}

// ScanDirWithOptions is ScanDir with explicit validation options.
func ScanDirWithOptions(root string, opts ValidationOptions) (*Bundle, error) {
	files, err := DiscoverFiles(root, nil)
	if err != nil {
		return nil, err
	}
	return processFiles(files, opts)
}

// Scan runs the four-stage pipeline using root and an optional scan_paths list.
func Scan(root string, scanPaths []string, opts ...ValidationOptions) (*Bundle, error) {
	validation := ValidationOptions{}
	if len(opts) > 0 {
		validation = opts[0]
	}
	files, err := DiscoverFiles(root, scanPaths)
	if err != nil {
		return nil, err
	}
	return processFiles(files, validation)
}

// LintPaths runs the scanner/merger/validator over the supplied paths.
func LintPaths(scanPaths []string) error {
	return LintPathsWithOptions(scanPaths, ValidationOptions{})
}

// LintPathsWithOptions is LintPaths with explicit validation options.
func LintPathsWithOptions(scanPaths []string, opts ValidationOptions) error {
	_, err := ScanPathsWithOptions(scanPaths, opts)
	return err
}

// LintDir runs the scanner/merger/validator over root (default ".").
func LintDir(root string) error {
	_, err := ScanDir(root)
	return err
}

// LintDirWithOptions is LintDir with explicit validation options.
func LintDirWithOptions(root string, opts ValidationOptions) error {
	_, err := ScanDirWithOptions(root, opts)
	return err
}

func processFiles(files []string, opts ValidationOptions) (*Bundle, error) {
	sources := make([]YAMLSource, 0, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w: read file: %v", file, ErrInvalidBundle, err)
		}
		if opts.FilePreprocessor != nil {
			absPath, err := filepath.Abs(file)
			if err != nil {
				return nil, fmt.Errorf("%s: %w: resolve file path: %w", file, ErrInvalidBundle, err)
			}
			data, err = opts.FilePreprocessor(context.Background(), absPath, data)
			if err != nil {
				return nil, fmt.Errorf("%s: %w: preprocess file: %w", file, ErrInvalidBundle, err)
			}
		}
		// Keep the discovered path (not absPath) so diagnostics remain stable.
		sources = append(sources, YAMLSource{Path: file, Content: data})
	}
	// The preprocessor has already run for every file.
	parseOpts := opts
	parseOpts.FilePreprocessor = nil
	return ParseFilesWithOptions(sources, parseOpts)
}

// ParseFilesWithOptions runs the same strict per-file parse and logical merge
// pipeline as the directory scanner over in-memory YAML sources. It is used by
// the Bundle plan/apply API where files arrive in the request body.
func ParseFilesWithOptions(sources []YAMLSource, opts ValidationOptions) (*Bundle, error) {
	merged := &Bundle{Version: BundleYAMLSchemaVersion}
	docCount := 0
	standaloneDocs := 0
	for i, src := range sources {
		path := src.Path
		if strings.TrimSpace(path) == "" {
			path = fmt.Sprintf("<file:%d>", i)
		}
		doc, err := parseDocumentOnly(path, src.Content)
		if err != nil {
			return nil, err
		}
		if doc.Bundle == nil {
			continue
		}
		docCount++
		if doc.LegacyJob || doc.EntityKind != "" {
			standaloneDocs++
		}
		if merged.Description == "" && strings.TrimSpace(doc.Bundle.Description) != "" {
			merged.Description = strings.TrimSpace(doc.Bundle.Description)
		}
		merged.Repositories = append(merged.Repositories, doc.Bundle.Repositories...)
		merged.Sources = append(merged.Sources, doc.Bundle.Sources...)
		merged.Backups = append(merged.Backups, doc.Bundle.Backups...)
		merged.Hooks = append(merged.Hooks, doc.Bundle.Hooks...)
		merged.Jobs = append(merged.Jobs, doc.Bundle.Jobs...)
	}
	validation := opts
	if docCount == 1 && standaloneDocs == 1 && validation.Lookup == nil {
		validation.Lookup = allowAllReferences
	}
	if err := ValidateBundleWithOptions(context.Background(), merged, validation); err != nil {
		return nil, err
	}
	return merged, nil
}

func sourceBytes(src any) ([]byte, error) {
	switch value := src.(type) {
	case []byte:
		return value, nil
	case string:
		return []byte(value), nil
	default:
		return nil, fmt.Errorf("%w: YAML source must be a string or []byte", ErrInvalidBundle)
	}
}

// ParseFile parses a single YAML document (Bundle v1 or legacy single-Job) and
// validates it. A standalone legacy single-Job document retains Job YAML v1
// offline semantics and skips bundle cross-reference checks; full Bundle
// documents always enforce cross-file references.
func ParseFile(file string, src []byte) (*Bundle, error) {
	bundle, _, err := ParseDocumentWithOptions(file, src, ValidationOptions{})
	return bundle, err
}

// ParseDocumentWithOptions parses one Bundle v1, single-entity or legacy
// single-Job YAML document with explicit validation options. The returned kind
// is non-empty for concise single-object documents (jobs for legacy Job YAML,
// otherwise the matching entity kind) and empty for Bundles. When no external
// lookup is supplied, standalone single-object documents skip cross-reference
// validation because their references may live in storage.
func ParseDocumentWithOptions(file string, src []byte, opts ValidationOptions) (*Bundle, EntityKind, error) {
	doc, err := parseDocumentOnly(file, src)
	if err != nil {
		return nil, "", err
	}
	validation := opts
	kind := doc.EntityKind
	if doc.LegacyJob {
		kind = EntityJobs
	}
	if validation.Lookup == nil && (doc.LegacyJob || doc.EntityKind != "") {
		validation.Lookup = allowAllReferences
	}
	if err := ValidateBundleWithOptions(context.Background(), doc.Bundle, validation); err != nil {
		return nil, "", err
	}
	return doc.Bundle, kind, nil
}

// ParseBundleFile is an alias for ParseFile.
func ParseBundleFile(file string, src []byte) (*Bundle, error) { return ParseFile(file, src) }

// ParseBundleYAML parses and validates a Bundle or legacy single-Job YAML from
// memory.
func ParseBundleYAML(src []byte) (*Bundle, error) { return ParseFile("<stdin>", src) }

// ParseBundle is a string/[]byte friendly alias for ParseBundleYAML.
func ParseBundle(src any) (*Bundle, error) {
	raw, err := sourceBytes(src)
	if err != nil {
		return nil, err
	}
	return ParseBundleYAML(raw)
}

// LintYAML lints a single in-memory document. Bundle documents are validated
// with full cross-file reference checks; legacy single-Job documents retain
// Job YAML v1 validation semantics because their referenced entities may live
// in storage.
func LintYAML(src any) error {
	return LintYAMLWithOptions(src, ValidationOptions{})
}

// LintYAMLWithOptions is LintYAML with explicit validation options.
func LintYAMLWithOptions(src any, opts ValidationOptions) error {
	raw, err := sourceBytes(src)
	if err != nil {
		return err
	}
	doc, err := parseDocumentOnly("<stdin>", raw)
	if err != nil {
		return err
	}
	validation := opts
	if validation.Lookup == nil && (doc.LegacyJob || doc.EntityKind != "") {
		validation.Lookup = allowAllReferences
	}
	return ValidateBundleWithOptions(context.Background(), doc.Bundle, validation)
}

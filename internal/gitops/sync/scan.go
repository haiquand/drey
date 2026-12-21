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
// registers decrypted secrets with red before parsing so parse/validation
// errors can never echo SOPS plaintext.
func scanBundle(ctx context.Context, workDir string, scanPaths []string, opts declarative.ValidationOptions, red *redactor) (*declarative.Bundle, map[string]bool, error) {
	absRoot, err := filepath.Abs(workDir)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: resolve workspace root: %v", ErrValidation, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: resolve workspace root symlinks: %v", ErrValidation, err)
	}
	if len(scanPaths) == 0 {
		scanPaths = []string{"."}
	}
	resolvedPaths := make([]string, 0, len(scanPaths))
	for _, raw := range scanPaths {
		resolved, err := resolveScanPath(realRoot, raw)
		if err != nil {
			return nil, nil, err
		}
		resolvedPaths = append(resolvedPaths, resolved)
	}
	files, err := declarative.DiscoverFiles(realRoot, resolvedPaths)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	sopsFiles := make(map[string]bool)
	var parseErrorStrings []string
	sources := make([]declarative.YAMLSource, 0, len(files))
	for _, file := range files {
		resolved, err := filepath.EvalSymlinks(file)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: discovered file could not be resolved", ErrValidation)
		}
		if !pathWithinRoot(realRoot, resolved, false) {
			return nil, nil, fmt.Errorf("%w: discovered file %q escapes the repository root via symlink", ErrValidation, filepath.Base(file))
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: read %s: %v", ErrValidation, filepath.Base(file), err)
		}
		isSOPS := sops.IsSOPSYAML(data)
		if opts.FilePreprocessor != nil {
			data, err = opts.FilePreprocessor(ctx, resolved, data)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %v", filepath.Base(file), err)
			}
		}
		rel, relErr := filepath.Rel(realRoot, file)
		if relErr != nil {
			rel = filepath.Base(file)
		}
		relPath := filepath.ToSlash(rel)
		if isSOPS {
			sopsFiles[relPath] = true
			for _, secret := range collectSOPSSecrets(data) {
				red.add(secret)
			}
			parseErrorStrings = append(parseErrorStrings, collectAllYAMLStrings(data)...)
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
		if len(sopsFiles) > 0 {
			clean := err.Error()
			for _, value := range parseErrorStrings {
				if value != "" {
					clean = strings.ReplaceAll(clean, value, "***")
				}
			}
			if red != nil {
				clean = red.scrub(clean)
			}
			err = wrapRedactedError(err, clean)
		} else if red != nil {
			err = red.err(err)
		}
		return nil, nil, err
	}
	return bundle, sopsFiles, nil
}

var nonSecretLeafKeys = map[string]struct{}{
	"name": {}, "names": {}, "repo_name": {}, "source_name": {}, "backup_name": {},
	"hook_name": {}, "job_name": {}, "agent_name": {},
	"type": {}, "version": {}, "location": {}, "locations": {}, "path": {}, "paths": {},
	"url": {}, "tags": {}, "tag": {}, "excludes": {}, "exclude": {},
	"cron": {}, "timezone": {}, "overlap": {}, "method": {},
	"secret_header": {}, "secret_prefix": {},
	"id": {}, "mode": {}, "uses": {}, "needs": {},
}

func isSecretFieldKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "password", "passwd", "secret", "token", "headers", "body_template",
		"authorization", "api_key", "apikey", "access_token", "refresh_token",
		"private_key", "passphrase", "credential", "credentials":
		return true
	}
	return strings.HasSuffix(k, "_password") || strings.HasSuffix(k, "_secret") ||
		strings.HasSuffix(k, "_token") || strings.HasSuffix(k, "_api_key") ||
		strings.HasSuffix(k, "_private_key")
}

// collectSOPSSecrets returns high-confidence secret scalar values from a
// decrypted SOPS YAML document: non-null scalar values under secret-bearing
// keys regardless of YAML tag, plus long leaf string values elsewhere.
// Mapping keys are never collected, and non-secret paths only accept strings.
func collectSOPSSecrets(src []byte) []string {
	decoder := yaml.NewDecoder(bytes.NewReader(src))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	add := func(value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		if _, dup := seen[value]; dup {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	var walk func(node *yaml.Node, parentKey string, inSecret bool)
	walk = func(node *yaml.Node, parentKey string, inSecret bool) {
		if node == nil {
			return
		}
		switch node.Kind {
		case yaml.DocumentNode, yaml.SequenceNode:
			for _, child := range node.Content {
				walk(child, parentKey, inSecret)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(node.Content); i += 2 {
				keyNode := node.Content[i]
				valueNode := node.Content[i+1]
				key := ""
				if keyNode != nil && keyNode.Kind == yaml.ScalarNode {
					key = keyNode.Value
				}
				walk(valueNode, key, inSecret || isSecretFieldKey(key))
			}
		case yaml.AliasNode:
			walk(node.Alias, parentKey, inSecret)
		case yaml.ScalarNode:
			if node.Tag == "!!null" || strings.TrimSpace(node.Value) == "" {
				return
			}
			if inSecret {
				add(node.Value)
				return
			}
			if node.Tag != "!!str" {
				return
			}
			if _, excluded := nonSecretLeafKeys[strings.ToLower(strings.TrimSpace(parentKey))]; excluded {
				return
			}
			if len(node.Value) >= 16 {
				add(node.Value)
			}
		}
	}
	walk(&document, "", false)
	return out
}

// collectAllYAMLStrings returns every non-null scalar value regardless of YAML
// tag (never mapping keys). It is used only to sanitize parse-error diagnostics
// for SOPS files.
func collectAllYAMLStrings(src []byte) []string {
	decoder := yaml.NewDecoder(bytes.NewReader(src))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	var walk func(node *yaml.Node)
	walk = func(node *yaml.Node) {
		if node == nil {
			return
		}
		switch node.Kind {
		case yaml.DocumentNode, yaml.SequenceNode:
			for _, child := range node.Content {
				walk(child)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(node.Content); i += 2 {
				walk(node.Content[i+1])
			}
		case yaml.AliasNode:
			walk(node.Alias)
		case yaml.ScalarNode:
			if node.Tag == "!!null" || strings.TrimSpace(node.Value) == "" {
				return
			}
			if _, dup := seen[node.Value]; dup {
				return
			}
			seen[node.Value] = struct{}{}
			out = append(out, node.Value)
		}
	}
	walk(&document)
	return out
}

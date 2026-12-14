package core

import (
	"os"
	"path/filepath"
)

// LocalRepositoryPathState classifies a local path before creating or adopting
// a repository. The values are stable strings so API clients can branch on them.
type LocalRepositoryPathState string

const (
	// RepositoryPathMissing means the path does not exist yet.
	RepositoryPathMissing LocalRepositoryPathState = "missing"
	// RepositoryPathEmptyDir means the path is an existing empty directory.
	RepositoryPathEmptyDir LocalRepositoryPathState = "empty_directory"
	// RepositoryPathResticRepository means the path already contains a restic
	// repository (a regular config file).
	RepositoryPathResticRepository LocalRepositoryPathState = "restic_repository"
	// RepositoryPathNonEmptyDir means the directory contains unrelated files.
	RepositoryPathNonEmptyDir LocalRepositoryPathState = "non_empty_directory"
	// RepositoryPathNotDirectory means the path exists but is not a directory.
	RepositoryPathNotDirectory LocalRepositoryPathState = "not_directory"
)

// LocalRepositoryPathInfo describes a candidate local repository location.
type LocalRepositoryPathInfo struct {
	Path               string
	State              LocalRepositoryPathState
	Exists             bool
	IsDirectory        bool
	IsEmpty            bool
	IsResticRepository bool
	Entries            int
	SuggestedName      string
}

// InspectLocalRepositoryPath classifies path without modifying it. It is used
// before restic init to refuse non-empty directories, and by the attach
// preflight to suggest a repository name.
func InspectLocalRepositoryPath(path string) (LocalRepositoryPathInfo, error) {
	cleaned := filepath.Clean(path)
	info := LocalRepositoryPathInfo{Path: cleaned, SuggestedName: suggestedRepositoryName(cleaned)}

	stat, err := os.Stat(cleaned)
	if err != nil {
		if os.IsNotExist(err) {
			info.State = RepositoryPathMissing
			return info, nil
		}
		return LocalRepositoryPathInfo{}, err
	}
	info.Exists = true
	info.IsDirectory = stat.IsDir()
	if !info.IsDirectory {
		info.State = RepositoryPathNotDirectory
		return info, nil
	}

	entries, err := os.ReadDir(cleaned)
	if err != nil {
		return LocalRepositoryPathInfo{}, err
	}
	info.Entries = len(entries)
	info.IsEmpty = len(entries) == 0
	info.IsResticRepository = isResticRepository(cleaned)
	switch {
	case info.IsResticRepository:
		info.State = RepositoryPathResticRepository
	case info.IsEmpty:
		info.State = RepositoryPathEmptyDir
	default:
		info.State = RepositoryPathNonEmptyDir
	}
	return info, nil
}

func isResticRepository(dir string) bool {
	stat, err := os.Stat(filepath.Join(dir, "config"))
	return err == nil && stat.Mode().IsRegular()
}

func suggestedRepositoryName(path string) string {
	base := filepath.Base(filepath.Clean(path))
	if base == "." || base == string(filepath.Separator) || base == "" {
		return ""
	}
	return base
}

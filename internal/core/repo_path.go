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

// RepositoryOnboardingAction is the deterministic action chosen for a local
// declarative repository location.
type RepositoryOnboardingAction string

const (
	// RepositoryOnboardingInit means restic init may run on the path.
	RepositoryOnboardingInit RepositoryOnboardingAction = "init"
	// RepositoryOnboardingAttach means an existing restic repository must be
	// password-verified and then attached without re-initializing it.
	RepositoryOnboardingAttach RepositoryOnboardingAction = "attach"
	// RepositoryOnboardingBlocked means initialization is refused.
	RepositoryOnboardingBlocked RepositoryOnboardingAction = "blocked"
	// RepositoryOnboardingConfirm means initialization is allowed only after
	// the operator explicitly confirms the repository name.
	RepositoryOnboardingConfirm RepositoryOnboardingAction = "requires_confirmation"
)

// NonEmptyDirectoryWarning is the stable warning surfaced when a declarative
// repository points at an existing non-empty directory that is not a restic
// repository.
const NonEmptyDirectoryWarning = "non-empty directory is not a restic repository; enable DREY_ALLOW_INIT_NONEMPTY_DIR to allow initialization"

// RepositoryOnboardingPlan is the read-only classification of a local
// repository target for declarative onboarding.
type RepositoryOnboardingPlan struct {
	Info                 LocalRepositoryPathInfo
	Action               RepositoryOnboardingAction
	Warning              string
	RequiresConfirmation bool
	Message              string
}

// PlanLocalRepositoryOnboarding classifies a local repository path without
// mutating the filesystem or running restic. confirmRepoName is the optional
// operator confirmation passed for non-empty directories.
func PlanLocalRepositoryOnboarding(location string, allowNonEmptyDir bool, confirmRepoName, repoName string) (RepositoryOnboardingPlan, error) {
	info, err := InspectLocalRepositoryPath(location)
	if err != nil {
		return RepositoryOnboardingPlan{}, err
	}
	plan := RepositoryOnboardingPlan{Info: info}
	switch info.State {
	case RepositoryPathMissing:
		plan.Action = RepositoryOnboardingInit
		plan.Message = "path does not exist and is safe for init"
	case RepositoryPathEmptyDir:
		plan.Action = RepositoryOnboardingInit
		plan.Message = "directory is empty and safe for init"
	case RepositoryPathResticRepository:
		plan.Action = RepositoryOnboardingAttach
		plan.Message = "path is an existing restic repository; verifying password before attach"
	case RepositoryPathNonEmptyDir:
		plan.Warning = NonEmptyDirectoryWarning
		switch {
		case !allowNonEmptyDir:
			plan.Action = RepositoryOnboardingBlocked
			plan.Message = NonEmptyDirectoryWarning
		case confirmRepoName == "" || confirmRepoName != repoName:
			plan.Action = RepositoryOnboardingConfirm
			plan.RequiresConfirmation = true
			plan.Message = "non-empty directory is not a restic repository; confirm_repo_name must match repository name " + repoName
		default:
			plan.Action = RepositoryOnboardingInit
			plan.Message = "non-empty directory confirmed for init by confirm_repo_name"
		}
	case RepositoryPathNotDirectory:
		plan.Action = RepositoryOnboardingBlocked
		plan.Message = "path exists but is not a directory"
	default:
		plan.Action = RepositoryOnboardingBlocked
		plan.Message = "path is not safe for init"
	}
	return plan, nil
}

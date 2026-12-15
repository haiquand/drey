package core

import (
	"fmt"
	"os"
	"strings"
)

// BackupPathStatus is the result of checking configured backup paths before a
// restic invocation. Existing paths are passed to restic; Missing paths are
// skipped and reported as warnings.
type BackupPathStatus struct {
	Existing []string
	Missing  []string
}

// CheckBackupPaths checks every path with os.Stat and partitions it into
// existing and missing entries while preserving configuration order.
func CheckBackupPaths(paths []string) BackupPathStatus {
	var status BackupPathStatus
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		if _, err := os.Stat(trimmed); err != nil {
			status.Missing = append(status.Missing, trimmed)
			continue
		}
		status.Existing = append(status.Existing, trimmed)
	}
	return status
}

// MissingPathWarnings converts missing source paths into non-fatal warnings
// suitable for a run summary.
func MissingPathWarnings(missing []string) []Warning {
	if len(missing) == 0 {
		return nil
	}
	warnings := make([]Warning, 0, len(missing))
	for _, path := range missing {
		warnings = append(warnings, Warning{
			Message: fmt.Sprintf("source path does not exist: %s", path),
			Item:    path,
			Source:  "path_missing",
		})
	}
	return warnings
}

// NoExistingPathsError builds the clear error recorded when every configured
// source path is missing and restic must not run (an empty snapshot would
// otherwise be created).
func NoExistingPathsError(missing []string) error {
	if len(missing) == 0 {
		return fmt.Errorf("no existing source paths to back up")
	}
	return fmt.Errorf("no existing source paths to back up (missing: %s)", strings.Join(missing, ", "))
}

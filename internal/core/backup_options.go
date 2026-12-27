package core

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
)

const (
	// DefaultCompression is the default restic --compression value.
	DefaultCompression = "auto"

	// EnvHostName overrides automatic host derivation for local server backups.
	EnvHostName = "DREY_HOST_NAME"

	// DefaultContainerHostName is used when running inside a container without
	// an explicit backup host or DREY_HOST_NAME.
	DefaultContainerHostName = "drey-server"
)

var resticSizePattern = regexp.MustCompile(`^[0-9]+[kKmMgGtTbB]?$`)

// ValidateBackupOptions validates strongly typed backup parameters before
// invoking restic. It never echoes raw input values that might contain
// sensitive data.
func ValidateBackupOptions(opts BackupOptions) error {
	if _, err := NormalizeCompression(opts.Compression); err != nil {
		return err
	}
	if opts.LimitUpload < 0 {
		return fmt.Errorf("backup: limit_upload must be >= 0")
	}
	if opts.LimitDownload < 0 {
		return fmt.Errorf("backup: limit_download must be >= 0")
	}
	if opts.ReadConcurrency < 0 || opts.ReadConcurrency > 32 {
		return fmt.Errorf("backup: read_concurrency must be 0 or between 1 and 32")
	}
	if _, err := NormalizeExcludeLargerThan(opts.ExcludeLargerThan); err != nil {
		return err
	}
	if strings.ContainsAny(opts.Host, "\r\n\x00") {
		return fmt.Errorf("backup: host must not contain control characters")
	}
	return nil
}

// NormalizeCompression trims and validates a restic --compression value
// ("" -> "auto", or one of "auto", "off", "max"). It never echoes raw input.
func NormalizeCompression(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultCompression, nil
	}
	switch trimmed {
	case "auto", "off", "max":
		return trimmed, nil
	default:
		return "", fmt.Errorf("backup: compression must be one of auto, off, max")
	}
}

// NormalizeExcludeLargerThan trims and validates a restic --exclude-larger-than
// size expression (e.g. 100M, 1G, 512B). It never echoes raw input.
func NormalizeExcludeLargerThan(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !resticSizePattern.MatchString(trimmed) {
		return "", fmt.Errorf("backup: exclude_larger_than must be a valid restic size (e.g. 100M, 1G, 512B)")
	}
	return trimmed, nil
}

// ValidateBackupPatternList trims and validates exclude/pattern/path list entries
// (excludes, iexcludes, exclude_files, exclude_if_present). It rejects empty
// entries, control characters, and parent-directory ("..") segments without
// echoing raw input values.
func ValidateBackupPatternList(field string, values []string) ([]string, error) {
	cleaned := make([]string, 0, len(values))
	for i, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, fmt.Errorf("%s[%d] must not be empty", field, i)
		}
		if hasControlChars(trimmed) {
			return nil, fmt.Errorf("%s[%d] must not contain control characters", field, i)
		}
		if hasParentDirSegment(trimmed) {
			return nil, fmt.Errorf("%s[%d] must not contain \"..\" segments", field, i)
		}
		cleaned = append(cleaned, trimmed)
	}
	return cleaned, nil
}

func hasControlChars(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasParentDirSegment(value string) bool {
	normalized := strings.ReplaceAll(value, "\\", "/")
	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

// ResolveHost derives the stable --host value for restic backup using the
// following precedence:
//  1. explicit backup host
//  2. explicit agentName (for remote Agent backups)
//  3. DREY_HOST_NAME environment variable
//  4. DefaultContainerHostName ("drey-server") inside a container
//  5. os.Hostname() on bare metal
func ResolveHost(explicit, agentName string) string {
	return resolveHostWith(
		explicit,
		agentName,
		os.Getenv,
		fileExists,
		os.Hostname,
	)
}

func resolveHostWith(
	explicit, agentName string,
	getenv func(string) string,
	exists func(string) bool,
	hostname func() (string, error),
) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return v
	}
	if v := strings.TrimSpace(agentName); v != "" {
		return v
	}
	if getenv != nil {
		if v := strings.TrimSpace(getenv(EnvHostName)); v != "" {
			return v
		}
	}
	if exists != nil && (exists("/.dockerenv") || exists("/run/.containerenv")) {
		return DefaultContainerHostName
	}
	if hostname != nil {
		if h, err := hostname(); err == nil {
			if v := strings.TrimSpace(h); v != "" {
				return v
			}
		}
	}
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isRESTRepoLocation(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return len(trimmed) >= len("rest:") && strings.EqualFold(trimmed[:len("rest:")], "rest:")
}

// withRepoLocationCredentials injects URL userinfo into a REST repository
// location (using url.UserPassword for proper URI escaping) so source
// credentials travel exclusively in RESTIC_FROM_REPOSITORY instead of argv.
// When user and pass are both empty and preventEnvFallback is true, it writes
// explicit empty userinfo (":@") so restic does not fall back to global
// RESTIC_REST_USERNAME/RESTIC_REST_PASSWORD on an unauthenticated source repo.
func withRepoLocationCredentials(raw, user, pass string, preventEnvFallback bool) string {
	trimmed := strings.TrimSpace(raw)
	if !isRESTRepoLocation(trimmed) {
		return trimmed
	}
	if user == "" && pass == "" && !preventEnvFallback {
		return trimmed
	}
	prefix := trimmed[:len("rest:")]
	target := trimmed[len("rest:"):]
	if !strings.Contains(target, "://") {
		return trimmed
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return trimmed
	}
	parsed.User = url.UserPassword(user, pass)
	return prefix + parsed.String()
}

// splitRepoLocationCredentials removes any embedded URL userinfo from a
// repository location (including Drey's canonical "rest:http(s)://..." form)
// so credentials never appear in restic argv. Extracted username/password
// values are returned solely for env injection and secret redaction.
func splitRepoLocationCredentials(raw string) (cleanLocation, user, pass string) {
	trimmed := strings.TrimSpace(raw)
	prefix := ""
	target := trimmed
	if len(trimmed) >= len("rest:") && strings.EqualFold(trimmed[:len("rest:")], "rest:") {
		prefix = trimmed[:len("rest:")]
		target = trimmed[len("rest:"):]
	}
	if !strings.Contains(target, "://") {
		return trimmed, "", ""
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.User == nil {
		return trimmed, "", ""
	}
	user = parsed.User.Username()
	pass, _ = parsed.User.Password()
	parsed.User = nil
	return prefix + parsed.String(), user, pass
}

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

var resticSizePattern = regexp.MustCompile(`^[0-9]+(?:[kKmMgGtT](?:i?[bB]?)?|[bB])?$`)

// ValidateBackupOptions validates strongly typed backup parameters before
// invoking restic. It never echoes raw input values that might contain
// sensitive data.
func ValidateBackupOptions(opts BackupOptions) error {
	if _, err := normalizeCompression(opts.Compression); err != nil {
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
	if _, err := normalizeExcludeLargerThan(opts.ExcludeLargerThan); err != nil {
		return err
	}
	if strings.ContainsAny(opts.Host, "\r\n\x00") {
		return fmt.Errorf("backup: host must not contain control characters")
	}
	return nil
}

func normalizeCompression(raw string) (string, error) {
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

func normalizeExcludeLargerThan(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !resticSizePattern.MatchString(trimmed) {
		return "", fmt.Errorf("backup: exclude_larger_than must be a valid restic size (e.g. 100M, 1G, 512B)")
	}
	return trimmed, nil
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

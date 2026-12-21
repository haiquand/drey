package main

import (
	"errors"
	"net/url"
	"strings"

	"github.com/haiquand/drey/internal/agentproto"
)

// resolveRepoLocation turns a run.dispatch repo_url into a restic repository
// location. Relative paths (for example /rest/<name>/) are joined against the
// configured server HTTP(S) base, preserving any base path. When repo_auth is
// present the short-lived Basic Auth credential is injected into the rest:
// URL in memory; callers must never log the result without redaction.
func resolveRepoLocation(server *url.URL, rawRepo string, auth *agentproto.RepoAuth) (string, error) {
	raw := strings.TrimSpace(rawRepo)
	if raw == "" {
		return "", errors.New("agent: repo_url is required")
	}
	if server == nil {
		return "", errors.New("agent: server URL is not configured")
	}

	inner := raw
	if len(inner) >= len("rest:") && strings.EqualFold(inner[:len("rest:")], "rest:") {
		inner = inner[len("rest:"):]
	}
	if strings.TrimSpace(inner) == "" {
		return "", errors.New("agent: invalid repo_url")
	}

	var target *url.URL
	switch {
	case strings.HasPrefix(inner, "/") && !strings.HasPrefix(inner, "//"):
		target = restBaseURL(server)
		target.Path = joinBasePath(target.Path, inner)
	case !strings.Contains(inner, "://") && !strings.HasPrefix(inner, "//"):
		// Accept a bare relative path as well; join it under the server base.
		target = restBaseURL(server)
		target.Path = joinBasePath(target.Path, "/"+inner)
	default:
		parsed, err := url.Parse(inner)
		if err != nil {
			// Never echo parse errors: the URL may embed credentials.
			return "", errors.New("agent: invalid repo_url")
		}
		switch strings.ToLower(parsed.Scheme) {
		case "http", "https":
		case "ws":
			parsed.Scheme = "http"
		case "wss":
			parsed.Scheme = "https"
		default:
			return "", errors.New("agent: unsupported repo_url scheme")
		}
		if parsed.Host == "" {
			return "", errors.New("agent: repo_url must include a host")
		}
		target = parsed
	}
	if target == nil || target.Host == "" {
		return "", errors.New("agent: repo_url must include a host")
	}
	if auth != nil {
		if strings.TrimSpace(auth.Username) == "" || auth.Token == "" {
			return "", errors.New("agent: invalid repo_auth")
		}
		target.User = url.UserPassword(auth.Username, auth.Token)
	}
	target.Fragment = ""
	return "rest:" + target.String(), nil
}

func joinBasePath(base, rel string) string {
	base = strings.TrimRight(base, "/")
	if !strings.HasPrefix(rel, "/") {
		rel = "/" + rel
	}
	return base + rel
}

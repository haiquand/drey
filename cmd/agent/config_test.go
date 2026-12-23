package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
)

func mapEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfigFlagsEnvAndTokenFile(t *testing.T) {
	t.Run("missing server", func(t *testing.T) {
		_, err := loadConfig([]string{"--token", "drey_ag_abc"}, mapEnv(nil))
		if err == nil || !strings.Contains(err.Error(), "--server") {
			t.Fatalf("loadConfig() error = %v, want missing server error", err)
		}
	})

	t.Run("invalid schemes and embedded credentials", func(t *testing.T) {
		for _, server := range []string{
			"ftp://example.com",
			"http://",
			"http://user:supersecret@example.com",
			"http://example.com?x=1",
			"http://example.com#frag",
		} {
			_, err := loadConfig([]string{"--server", server, "--token", "drey_ag_abc"}, mapEnv(nil))
			if err == nil {
				t.Fatalf("loadConfig(%q) error = nil, want error", server)
			}
			if strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), "drey_ag_abc") {
				t.Fatalf("loadConfig(%q) error leaks secret: %v", server, err)
			}
		}
	})

	t.Run("missing token", func(t *testing.T) {
		_, err := loadConfig([]string{"--server", "http://example.com"}, mapEnv(nil))
		if err == nil || !strings.Contains(err.Error(), "token") {
			t.Fatalf("loadConfig() error = %v, want missing token error", err)
		}
	})

	t.Run("mutually exclusive flags do not echo token", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(path, []byte("drey_ag_file_secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadConfig([]string{
			"--server", "http://example.com",
			"--token", "drey_ag_flag_secret",
			"--token-file", path,
		}, mapEnv(nil))
		if err == nil {
			t.Fatal("loadConfig() error = nil, want mutual exclusion error")
		}
		for _, needle := range []string{"drey_ag_flag_secret", "drey_ag_file_secret"} {
			if strings.Contains(err.Error(), needle) {
				t.Fatalf("error leaks token %q: %v", needle, err)
			}
		}
	})

	t.Run("mutually exclusive env sources", func(t *testing.T) {
		env := mapEnv(map[string]string{
			"DREY_SERVER_URL":       "http://example.com",
			"DREY_AGENT_TOKEN":      "drey_ag_env_token",
			"DREY_AGENT_TOKEN_FILE": "/tmp/does-not-matter",
		})
		_, err := loadConfig(nil, env)
		if err == nil || strings.Contains(err.Error(), "drey_ag_env_token") {
			t.Fatalf("loadConfig() error = %v, want redacted mutual exclusion error", err)
		}
	})

	t.Run("env defaults and flag overrides", func(t *testing.T) {
		env := mapEnv(map[string]string{
			"DREY_SERVER_URL":  "http://env.example.com/base/",
			"DREY_AGENT_TOKEN": "drey_ag_env_token",
			"RESTIC_BIN":       "/usr/bin/restic",
		})
		cfg, err := loadConfig(nil, env)
		if err != nil {
			t.Fatalf("loadConfig() error = %v", err)
		}
		if cfg.ServerURL.String() != "http://env.example.com/base" {
			t.Fatalf("ServerURL = %q", cfg.ServerURL.String())
		}
		if cfg.Token != "drey_ag_env_token" {
			t.Fatal("token mismatch")
		}
		if cfg.ResticPath != "/usr/bin/restic" {
			t.Fatalf("ResticPath = %q", cfg.ResticPath)
		}

		cfg, err = loadConfig([]string{
			"--server", "https://flag.example.com",
			"--token", "drey_ag_flag_token",
			"--restic-bin", "/opt/restic",
			"--insecure-skip-verify",
		}, env)
		if err != nil {
			t.Fatalf("loadConfig(flags) error = %v", err)
		}
		if cfg.ServerURL.String() != "https://flag.example.com" || cfg.Token != "drey_ag_flag_token" ||
			cfg.ResticPath != "/opt/restic" || !cfg.InsecureSkipVerify {
			t.Fatalf("flag override config = %+v", cfg)
		}
	})

	t.Run("flag token-file overrides env token", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(path, []byte("  drey_ag_from_file\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := mapEnv(map[string]string{
			"DREY_SERVER_URL":  "http://example.com",
			"DREY_AGENT_TOKEN": "drey_ag_env_token",
		})
		cfg, err := loadConfig([]string{"--token-file", path}, env)
		if err != nil {
			t.Fatalf("loadConfig(--token-file) error = %v", err)
		}
		if cfg.Token != "drey_ag_from_file" || cfg.TokenFile != path {
			t.Fatalf("token file config = %+v", cfg)
		}
	})

	t.Run("token file permissions warning", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX permission bits are not enforced on Windows")
		}
		path := filepath.Join(t.TempDir(), "token")
		token := "drey_ag_secret_file_token"
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadConfig([]string{"--server", "http://example.com", "--token-file", path}, mapEnv(nil))
		if err != nil {
			t.Fatalf("loadConfig(0600) error = %v", err)
		}
		if cfg.Token != token {
			t.Fatal("token mismatch")
		}
		if cfg.TokenFileWarning != "" {
			t.Fatalf("unexpected warning for 0600 file: %q", cfg.TokenFileWarning)
		}

		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err = loadConfig([]string{"--server", "http://example.com", "--token-file", path}, mapEnv(nil))
		if err != nil {
			t.Fatalf("loadConfig(0644) error = %v", err)
		}
		if cfg.TokenFileWarning == "" || !strings.Contains(cfg.TokenFileWarning, "0600") {
			t.Fatalf("TokenFileWarning = %q, want permission warning", cfg.TokenFileWarning)
		}
		if strings.Contains(cfg.TokenFileWarning, token) {
			t.Fatalf("permission warning leaks token: %q", cfg.TokenFileWarning)
		}
	})

	t.Run("empty token file rejected", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "empty")
		if err := os.WriteFile(path, []byte(" \n\t"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig([]string{"--server", "http://example.com", "--token-file", path}, mapEnv(nil)); err == nil {
			t.Fatal("loadConfig(empty token file) error = nil, want error")
		}
	})

	t.Run("version flag skips required config", func(t *testing.T) {
		cfg, err := loadConfig([]string{"--version"}, mapEnv(nil))
		if err != nil {
			t.Fatalf("loadConfig(--version) error = %v", err)
		}
		if !cfg.ShowVersion {
			t.Fatal("ShowVersion = false, want true")
		}
	})

	t.Run("config formatting redacts token", func(t *testing.T) {
		cfg, err := loadConfig([]string{"--server", "http://example.com", "--token", "drey_ag_hidden_token"}, mapEnv(nil))
		if err != nil {
			t.Fatal(err)
		}
		rendered := fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, cfg)
		if strings.Contains(rendered, "drey_ag_hidden_token") {
			t.Fatalf("formatted config leaks token: %s", rendered)
		}
	})
}

func TestRunLogsTokenFilePermissionWarningWithoutLeakingToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	path := filepath.Join(t.TempDir(), "token")
	token := "drey_ag_warning_secret_token"
	if err := os.WriteFile(path, []byte(token), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	err := run(ctx, []string{
		"--server", "http://127.0.0.1:1",
		"--token-file", path,
		"--restic-bin", "restic",
	}, mapEnv(nil), &stdout, &stderr)
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
	logs := stderr.String()
	if !strings.Contains(logs, "0600") || !strings.Contains(logs, "permissive") {
		t.Fatalf("logs missing permission warning: %s", logs)
	}
	if strings.Contains(logs, token) {
		t.Fatalf("logs leak token: %s", logs)
	}
}

func TestRunWarnsOnPlaintextRemoteWebSocket(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	const token = "drey_ag_plaintext_warning_secret"
	var stdout, stderr bytes.Buffer
	if err := run(ctx, []string{
		"--server", "ws://agent.example.com:8080",
		"--token", token,
		"--restic-bin", "restic",
	}, mapEnv(nil), &stdout, &stderr); err != nil {
		t.Fatalf("run(ws remote) error = %v", err)
	}
	logs := stderr.String()
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "plaintext") || !strings.Contains(logs, "wss://") {
		t.Fatalf("remote ws:// startup logs missing plaintext warning: %s", logs)
	}
	if strings.Contains(logs, token) {
		t.Fatalf("startup logs leaked token: %s", logs)
	}

	for _, server := range []string{"ws://127.0.0.1:8080", "ws://[::1]:8080", "wss://agent.example.com"} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		stdout.Reset()
		stderr.Reset()
		if err := run(ctx, []string{
			"--server", server,
			"--token", token,
			"--restic-bin", "restic",
		}, mapEnv(nil), &stdout, &stderr); err != nil {
			t.Fatalf("run(%s) error = %v", server, err)
		}
		if logs := stderr.String(); strings.Contains(logs, "plaintext WebSocket connection to non-loopback") {
			t.Fatalf("run(%s) unexpectedly warned about plaintext remote: %s", server, logs)
		}
	}
}

func TestServerEndpointURLDerivation(t *testing.T) {
	cases := []struct {
		name     string
		server   string
		wsWant   string
		restWant string
	}{
		{
			name: "http root", server: "http://example.com:8080/",
			wsWant:   "ws://example.com:8080/api/v1/agents/ws",
			restWant: "http://example.com:8080",
		},
		{
			name: "https base path", server: "https://example.com/drey/",
			wsWant:   "wss://example.com/drey/api/v1/agents/ws",
			restWant: "https://example.com/drey",
		},
		{
			name: "ws base path", server: "ws://host:9000/base",
			wsWant:   "ws://host:9000/base/api/v1/agents/ws",
			restWant: "http://host:9000/base",
		},
		{
			name: "wss base path", server: "wss://host:9443/base/",
			wsWant:   "wss://host:9443/base/api/v1/agents/ws",
			restWant: "https://host:9443/base",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, err := normalizeServerURL(tc.server)
			if err != nil {
				t.Fatalf("normalizeServerURL() error = %v", err)
			}
			if got := wsEndpoint(server); got != tc.wsWant {
				t.Fatalf("wsEndpoint() = %q, want %q", got, tc.wsWant)
			}
			if got := restBaseURL(server).String(); got != tc.restWant {
				t.Fatalf("restBaseURL() = %q, want %q", got, tc.restWant)
			}
		})
	}
}

func TestResolveRepoLocation(t *testing.T) {
	parse := func(t *testing.T, serverRaw string) *url.URL {
		t.Helper()
		u, err := normalizeServerURL(serverRaw)
		if err != nil {
			t.Fatalf("normalizeServerURL(%q): %v", serverRaw, err)
		}
		return u
	}
	parseLocation := func(t *testing.T, location string) *url.URL {
		t.Helper()
		if !strings.HasPrefix(location, "rest:") {
			t.Fatalf("location = %q, want rest: prefix", location)
		}
		u, err := url.Parse(strings.TrimPrefix(location, "rest:"))
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", location, err)
		}
		return u
	}

	t.Run("relative path with auth", func(t *testing.T) {
		loc, err := resolveRepoLocation(parse(t, "http://192.168.1.10:8080"), "/rest/prod/", &agentproto.RepoAuth{Username: "drey", Token: "drey_ep_abc"})
		if err != nil {
			t.Fatalf("resolveRepoLocation() error = %v", err)
		}
		u := parseLocation(t, loc)
		if u.Scheme != "http" || u.Host != "192.168.1.10:8080" || u.Path != "/rest/prod/" {
			t.Fatalf("resolved = %s", loc)
		}
		if u.User == nil || u.User.Username() != "drey" {
			t.Fatalf("userinfo missing: %s", loc)
		}
		password, _ := u.User.Password()
		if password != "drey_ep_abc" {
			t.Fatal("auth token mismatch")
		}
	})

	t.Run("relative path preserves base path and TLS mapping", func(t *testing.T) {
		for _, tc := range []struct {
			server   string
			wantHost string
			wantPath string
			wantShem string
		}{
			{"https://drey.example.com/base/", "drey.example.com", "/base/rest/prod/", "https"},
			{"ws://host:8080", "host:8080", "/rest/prod/", "http"},
			{"wss://host:8443/base", "host:8443", "/base/rest/prod/", "https"},
		} {
			loc, err := resolveRepoLocation(parse(t, tc.server), "/rest/prod/", nil)
			if err != nil {
				t.Fatalf("%s: resolveRepoLocation() error = %v", tc.server, err)
			}
			u := parseLocation(t, loc)
			if u.Scheme != tc.wantShem || u.Host != tc.wantHost || u.Path != tc.wantPath || u.User != nil {
				t.Fatalf("%s: resolved = %s", tc.server, loc)
			}
		}
	})

	t.Run("absolute public rest URL with auth", func(t *testing.T) {
		loc, err := resolveRepoLocation(parse(t, "http://ignored.local"), "rest:https://drey.example.com/rest/prod/", &agentproto.RepoAuth{Username: "agent", Token: "drey_ep_public"})
		if err != nil {
			t.Fatalf("resolveRepoLocation() error = %v", err)
		}
		u := parseLocation(t, loc)
		if u.Scheme != "https" || u.Host != "drey.example.com" || u.Path != "/rest/prod/" {
			t.Fatalf("resolved = %s", loc)
		}
		pw, _ := u.User.Password()
		if u.User.Username() != "agent" || pw != "drey_ep_public" {
			t.Fatal("auth injection mismatch")
		}
	})

	t.Run("external rest without auth is preserved", func(t *testing.T) {
		for _, raw := range []string{
			"rest:https://backup.example.net/repo",
			"https://backup.example.net/repo",
		} {
			loc, err := resolveRepoLocation(parse(t, "http://ignored.local"), raw, nil)
			if err != nil {
				t.Fatalf("resolveRepoLocation(%q) error = %v", raw, err)
			}
			if loc != "rest:https://backup.example.net/repo" {
				t.Fatalf("resolved = %q", loc)
			}
			if strings.Contains(loc, "drey_ep_") || strings.Contains(loc, "@") {
				t.Fatalf("external location unexpectedly has credentials: %q", loc)
			}
		}
	})

	t.Run("special characters in auth are URL encoded", func(t *testing.T) {
		loc, err := resolveRepoLocation(parse(t, "http://host"), "/rest/p/", &agentproto.RepoAuth{Username: "u", Token: "p@ss:w/rd"})
		if err != nil {
			t.Fatalf("resolveRepoLocation() error = %v", err)
		}
		if strings.Contains(loc, "p@ss:w/rd") {
			t.Fatalf("location leaked raw special credential: %q", loc)
		}
		u := parseLocation(t, loc)
		pw, _ := u.User.Password()
		if pw != "p@ss:w/rd" {
			t.Fatalf("decoded password = %q", pw)
		}
	})

	t.Run("invalid URL errors do not leak credentials", func(t *testing.T) {
		_, err := resolveRepoLocation(parse(t, "http://host"), "rest:https://user:supersecret@[::1", &agentproto.RepoAuth{Username: "u", Token: "drey_ep_secret"})
		if err == nil {
			t.Fatal("resolveRepoLocation() error = nil, want error")
		}
		for _, needle := range []string{"supersecret", "drey_ep_secret"} {
			if strings.Contains(err.Error(), needle) {
				t.Fatalf("error leaks %q: %v", needle, err)
			}
		}
	})
}

func TestRedactionHidesCredentialsTokensAndURLUserInfo(t *testing.T) {
	input := strings.Join([]string{
		"failed rest:https://drey:drey_ep_token123@example.com/rest/prod/",
		"password=restic_pw_super_secret",
		"token=drey_ag_agent456",
		"basic=dXNlcjpwYXNz",
		"encoded=p%40ss%3Aw%2Frd",
		"plainHTTP=http://user:pass@host/path",
	}, " ")
	out := redactSecrets(input,
		"restic_pw_super_secret",
		"drey_ep_token123",
		"drey_ag_agent456",
		"dXNlcjpwYXNz",
		"p@ss:w/rd",
	)
	for _, needle := range []string{
		"drey_ep_", "drey_ag_", "drey_ep_token123", "drey_ag_agent456",
		"restic_pw_super_secret", "drey:drey_ep_token123@",
		"user:pass@", "p%40ss%3Aw%2Frd", "dXNlcjpwYXNz",
	} {
		if strings.Contains(out, needle) {
			t.Fatalf("redacted output still contains %q: %q", needle, out)
		}
	}
	if !strings.Contains(out, "***") {
		t.Fatalf("redacted output missing *** marker: %q", out)
	}
}

func TestBackoffCalculation(t *testing.T) {
	base := time.Second
	cap := 30 * time.Second
	// jitter=0.5 yields factor 1.0 for normal backoff.
	wantNormal := []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second}
	for attempt, want := range wantNormal {
		got := computeNormalBackoff(attempt, 0.5, base, cap)
		if got != want {
			t.Fatalf("normal attempt %d = %v, want %v", attempt, got, want)
		}
	}
	if low := computeNormalBackoff(0, 0, base, cap); low != 800*time.Millisecond {
		t.Fatalf("normal low jitter = %v, want 800ms", low)
	}
	if high := computeNormalBackoff(0, 1, base, cap); high != 1200*time.Millisecond {
		t.Fatalf("normal high jitter = %v, want 1.2s", high)
	}
	if max := computeNormalBackoff(10, 1, base, cap); max != 36*time.Second {
		t.Fatalf("normal max with jitter = %v, want 36s", max)
	}

	authBase := 30 * time.Second
	authCap := 5 * time.Minute
	if got := computeAuthBackoff(0, 0, authBase, authCap); got != 30*time.Second {
		t.Fatalf("auth attempt 0 = %v, want 30s", got)
	}
	if got := computeAuthBackoff(1, 0, authBase, authCap); got != 60*time.Second {
		t.Fatalf("auth attempt 1 = %v, want 60s", got)
	}
	if got := computeAuthBackoff(10, 0, authBase, authCap); got != 5*time.Minute {
		t.Fatalf("auth attempt 10 = %v, want cap 5m", got)
	}
	if got := computeAuthBackoff(0, 1, authBase, authCap); got != 37500*time.Millisecond {
		t.Fatalf("auth attempt 0 max jitter = %v, want 37.5s", got)
	}
	if computeAuthBackoff(0, 0.5, authBase, authCap) <= computeNormalBackoff(10, 0.5, base, cap) {
		t.Fatal("auth backoff floor should exceed normal cap")
	}
}

func TestDispatchSecretsIncludesExternalRESTAuth(t *testing.T) {
	payload := agentproto.RunDispatchPayload{
		RunID: "run-1", Operation: "backup", RepoURL: "rest:https://example.com/repo",
		ResticPassword: "repo-password", RestUsername: "basic-user", RestPassword: "basic-password",
		Sources: []string{"/data"},
	}
	secrets := dispatchSecrets("agent-token", payload)
	basic := base64.StdEncoding.EncodeToString([]byte("basic-user:basic-password"))
	text := "failed basic-user:basic-password " + basic
	redacted := redactSecrets(text, secrets...)
	if strings.Contains(redacted, "basic-password") || strings.Contains(redacted, basic) {
		t.Fatalf("redactSecrets() leaked external REST credentials: %q", redacted)
	}
}

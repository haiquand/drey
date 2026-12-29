package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestPullerDebugLogsAreSanitized(t *testing.T) {
	const (
		pat        = "ghp_1234567890abcdefghijklmnopgit"
		urlSecret  = "https://user:giturlpass214@example.com/org/repo.git?token=querysecret214"
		agentToken = "drey_ag_git_debug_secret_214"
		repoToken  = "drey_rp_git_debug_secret_214"
		ephemeral  = "drey_ep_git_debug_secret_214"
		restPass   = "git-restic-secret-password-214"
		ageKey     = "AGE-SECRET-KEY-1GITDEBUGSECRET214"
	)
	sentinels := []string{pat, "giturlpass214", "querysecret214", agentToken, repoToken, ephemeral, restPass, ageKey, basicAuthEncoded(pat)}

	// Direct sanitizeLogURL and logOp redaction check.
	if got := sanitizeLogURL(urlSecret, pat); got != "https://example.com/org/repo.git" {
		t.Fatalf("sanitizeLogURL() = %q, want %q", got, "https://example.com/org/repo.git")
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	dir := t.TempDir()
	puller := NewPuller(dir, WithLogger(logger))

	puller.logOp(context.Background(), "git.clone", urlSecret, "main", pat, 0,
		errors.New("failed auth="+pat+" basic="+basicAuthEncoded(pat)+" agent="+agentToken+" repo="+repoToken+" ep="+ephemeral+" RESTIC_PASSWORD="+restPass+" age="+ageKey))

	directLog := logs.String()
	for _, secret := range sentinels {
		if strings.Contains(directLog, secret) {
			t.Fatalf("logOp leaked %q:\n%s", secret, directLog)
		}
	}
	var directEntry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(directLog)), &directEntry); err != nil {
		t.Fatalf("invalid JSON log line %q: %v", directLog, err)
	}
	if directEntry["msg"] != "git.clone" ||
		directEntry["url"] != "https://example.com/org/repo.git" ||
		directEntry["branch"] != "main" ||
		directEntry["ok"] != false {
		t.Fatalf("unexpected git.clone log entry: %v", directEntry)
	}
	if _, ok := directEntry["duration_ms"]; !ok {
		t.Fatalf("git.clone log missing duration_ms: %v", directEntry)
	}

	// End-to-end clone + fetch + reset over HTTPS with PAT.
	repo := newTestRepo(t)
	repo.commit(t, map[string]string{"bundle.yaml": "version: 1\n"})
	ts := startHTTPSGitServer(t, repo, pat, nil, nil)

	logs.Reset()
	repoURL := ts.URL + "/repo.git"
	if _, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "logged-sync",
		RepoURL: repoURL,
		Branch:  "main",
		PAT:     pat,
	}); err != nil {
		t.Fatalf("Sync(clone) error = %v", err)
	}
	repo.commit(t, map[string]string{"bundle.yaml": "version: 2\n"})
	if _, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "logged-sync",
		RepoURL: repoURL,
		Branch:  "main",
		PAT:     pat,
	}); err != nil {
		t.Fatalf("Sync(fetch) error = %v", err)
	}

	all := logs.String()
	for _, secret := range sentinels {
		if strings.Contains(all, secret) {
			t.Fatalf("git DEBUG logs leaked %q:\n%s", secret, all)
		}
	}
	var sawClone, sawFetch, sawReset bool
	for _, line := range strings.Split(strings.TrimSpace(all), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if entry["url"] != repoURL {
			t.Fatalf("log entry url = %v, want %q", entry["url"], repoURL)
		}
		if entry["branch"] != "main" {
			t.Fatalf("log entry branch = %v, want main", entry["branch"])
		}
		if _, ok := entry["duration_ms"]; !ok {
			t.Fatalf("log entry missing duration_ms: %v", entry)
		}
		switch entry["msg"] {
		case "git.clone":
			sawClone = true
			if entry["ok"] != true {
				t.Fatalf("git.clone ok = %v, want true", entry["ok"])
			}
		case "git.fetch":
			sawFetch = true
			if entry["ok"] != true {
				t.Fatalf("git.fetch ok = %v, want true", entry["ok"])
			}
		case "git.reset":
			sawReset = true
			if entry["ok"] != true {
				t.Fatalf("git.reset ok = %v, want true", entry["ok"])
			}
		}
	}
	if !sawClone || !sawFetch || !sawReset {
		t.Fatalf("git DEBUG logs missing clone/fetch/reset events:\n%s", all)
	}

	// Failing fetch with wrong PAT logs ok=false without leaking PAT.
	logs.Reset()
	const wrongPAT = "ghp_wrong_secret_log_test_214"
	if _, err := puller.Sync(context.Background(), PullRequest{
		SyncID:  "logged-sync-fail",
		RepoURL: repoURL,
		Branch:  "main",
		PAT:     wrongPAT,
	}); err == nil {
		t.Fatal("Sync(wrong PAT) succeeded, want error")
	}
	failLogs := logs.String()
	for _, secret := range []string{pat, wrongPAT, basicAuthEncoded(wrongPAT), basicAuthEncoded(pat)} {
		if strings.Contains(failLogs, secret) {
			t.Fatalf("failing git DEBUG log leaked secret:\n%s", failLogs)
		}
	}
	sawFail := false
	for _, line := range strings.Split(strings.TrimSpace(failLogs), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] == "git.clone" && entry["ok"] == false {
			sawFail = true
		}
	}
	if !sawFail {
		t.Fatalf("failing clone did not log ok=false:\n%s", failLogs)
	}

	// INFO logger and nil logger stay quiet.
	logs.Reset()
	infoPuller := NewPuller(dir, WithAllowLocalRepos(true), WithLogger(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))))
	if _, err := infoPuller.Sync(context.Background(), PullRequest{
		SyncID:  "info-sync",
		RepoURL: repo.bare,
		Branch:  "main",
	}); err != nil {
		t.Fatalf("info puller Sync error = %v", err)
	}
	if logs.Len() != 0 {
		t.Fatalf("INFO logger emitted git debug logs:\n%s", logs.String())
	}

	nilPuller := NewPuller(dir, WithAllowLocalRepos(true), WithLogger(nil))
	if _, err := nilPuller.Sync(context.Background(), PullRequest{
		SyncID:  "nil-sync",
		RepoURL: repo.bare,
		Branch:  "main",
	}); err != nil {
		t.Fatalf("nil logger puller Sync error = %v", err)
	}
}

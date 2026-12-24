package restserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestResticCLIIntegration drives the real restic binary against an
// httptest.Server running this package on top of a real SQLite store. It covers
// the operations an Agent performs end to end: init, backup, snapshots, restore
// and unlock, plus the append-only restrictions (backup allowed, forget/prune
// refused, unlock still allowed).
func TestResticCLIIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping restic integration test in -short mode")
	}
	t.Parallel()
	resticBin, err := exec.LookPath("restic")
	if err != nil {
		t.Skip("restic binary not found in PATH; skipping CLI integration test")
	}
	requireResticVersion(t, resticBin)

	repositoryDir := filepath.Join(t.TempDir(), "restic-repository")
	const repositoryPassword = "integration-repository-password"

	s := openTestStore(t)
	repository := createTestRepository(t, s, testRepoName, repositoryDir)
	readWriteToken := createTestToken(t, s, repository.ID, "agent-rw", false)
	appendToken := createTestToken(t, s, repository.ID, "agent-append", true)

	adapter := NewStoreAdapter(s)
	handler, err := New(Options{
		Authenticator:  adapter,
		Repositories:   adapter,
		HandlerFactory: LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()

	repositoryURL := "rest:" + server.URL + "/rest/" + repository.Name
	cacheDir := t.TempDir()
	homeDir := t.TempDir()

	newRunner := func(token string) *resticRunner {
		return &resticRunner{
			t:    t,
			bin:  resticBin,
			url:  repositoryURL,
			home: homeDir,
			env: []string{
				"RESTIC_PASSWORD=" + repositoryPassword,
				"RESTIC_REST_USERNAME=agent",
				"RESTIC_REST_PASSWORD=" + token,
				"RESTIC_CACHE_DIR=" + cacheDir,
				"PATH=" + os.Getenv("PATH"),
			},
		}
	}
	rw := newRunner(readWriteToken)
	appendOnly := newRunner(appendToken)

	t.Run("unauthenticated request is challenged", func(t *testing.T) {
		response, err := http.Get(server.URL + "/rest/" + repository.Name + "/config")
		if err != nil {
			t.Fatalf("GET config error = %v", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", response.StatusCode)
		}
		if got := response.Header.Get("WWW-Authenticate"); got != `Basic realm="drey"` {
			t.Fatalf("WWW-Authenticate = %q", got)
		}
	})

	t.Run("unknown repository is not enumerable", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, server.URL+"/rest/does-not-exist/config", nil)
		if err != nil {
			t.Fatalf("NewRequest() error = %v", err)
		}
		req.SetBasicAuth("agent", readWriteToken)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET unknown repo error = %v", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", response.StatusCode)
		}
	})

	t.Run("init", func(t *testing.T) {
		if _, err := rw.run("init"); err != nil {
			t.Fatalf("restic init failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(repositoryDir, "config")); err != nil {
			t.Fatalf("repository config missing after init: %v", err)
		}
	})

	sourceDir := filepath.Join(t.TempDir(), "source")
	if err := os.MkdirAll(filepath.Join(sourceDir, "nested"), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	firstFile := filepath.Join(sourceDir, "hello.txt")
	if err := os.WriteFile(firstFile, []byte("first backup payload\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "nested", "second.txt"), []byte("nested payload\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	t.Run("backup", func(t *testing.T) {
		if _, err := rw.run("backup", sourceDir); err != nil {
			t.Fatalf("restic backup failed: %v", err)
		}
	})

	t.Run("snapshots", func(t *testing.T) {
		out, err := rw.run("snapshots", "--json")
		if err != nil {
			t.Fatalf("restic snapshots failed: %v", err)
		}
		var snapshots []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(out), &snapshots); err != nil {
			t.Fatalf("cannot parse snapshots JSON: %v\noutput: %s", err, out)
		}
		if len(snapshots) != 1 {
			t.Fatalf("snapshot count = %d, want 1", len(snapshots))
		}
		if len(snapshots[0].ID) != 64 {
			t.Fatalf("snapshot id = %q, want 64 hex characters", snapshots[0].ID)
		}
	})

	t.Run("restore", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "restored")
		if _, err := rw.run("restore", "latest", "--target", target); err != nil {
			t.Fatalf("restic restore failed: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(target, sourceDir, "hello.txt"))
		if err != nil {
			t.Fatalf("restored file missing: %v", err)
		}
		if string(got) != "first backup payload\n" {
			t.Fatalf("restored content = %q", got)
		}
		nested, err := os.ReadFile(filepath.Join(target, sourceDir, "nested", "second.txt"))
		if err != nil {
			t.Fatalf("restored nested file missing: %v", err)
		}
		if string(nested) != "nested payload\n" {
			t.Fatalf("restored nested content = %q", nested)
		}
	})

	t.Run("unlock", func(t *testing.T) {
		if _, err := rw.run("unlock"); err != nil {
			t.Fatalf("restic unlock failed: %v", err)
		}
	})

	t.Run("append-only backup is allowed", func(t *testing.T) {
		appended := filepath.Join(sourceDir, "appended.txt")
		if err := os.WriteFile(appended, []byte("append-only payload\n"), 0o600); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		if _, err := appendOnly.run("backup", sourceDir); err != nil {
			t.Fatalf("append-only backup failed: %v", err)
		}
	})

	t.Run("append-only forget and prune are refused", func(t *testing.T) {
		out, err := appendOnly.run("forget", "--prune", "--keep-last", "1")
		if err == nil {
			t.Fatalf("append-only forget succeeded, want 403 refusal:\n%s", out)
		}
		if !strings.Contains(out, "403") && !strings.Contains(strings.ToLower(out), "forbidden") {
			t.Fatalf("forget failure does not look like a 403 refusal:\n%s", out)
		}
	})

	t.Run("append-only unlock still removes locks", func(t *testing.T) {
		// Plant a lock so `unlock --remove-all` has to issue DELETE against
		// locks/, which is the one object type an append-only token may delete.
		lockPath, lockID, err := plantStaleLock(t, server.URL, repository.Name, repositoryDir, appendToken)
		if err != nil {
			t.Fatalf("plantStaleLock() error = %v", err)
		}
		if _, err := os.Stat(lockPath); err != nil {
			t.Fatalf("planted lock file missing: %v", err)
		}
		out, err := appendOnly.run("unlock", "--remove-all")
		if err != nil {
			t.Fatalf("append-only unlock failed: %v\n%s", err, out)
		}
		t.Logf("unlock output:\n%s", out)
		if _, err := os.Stat(lockPath); err == nil {
			t.Fatalf("lock %s was not removed by unlock over an append-only token", lockID)
		} else if !os.IsNotExist(err) {
			t.Fatalf("stat of lock file: %v", err)
		}
	})

	t.Run("snapshots remain readable for the append-only token", func(t *testing.T) {
		out, err := appendOnly.run("snapshots", "--json")
		if err != nil {
			t.Fatalf("append-only snapshots failed: %v\n%s", err, out)
		}
		var snapshots []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(out), &snapshots); err != nil {
			t.Fatalf("cannot parse snapshots JSON: %v", err)
		}
		if len(snapshots) != 2 {
			t.Fatalf("snapshot count = %d, want 2 after the append-only backup", len(snapshots))
		}
	})
}

// plantStaleLock writes a valid restic lock blob directly through the REST API
// and returns its filesystem path and blob id.
func plantStaleLock(t *testing.T, serverURL, repoName, repositoryDir, token string) (path, lockID string, err error) {
	t.Helper()
	lock := fmt.Sprintf(`{"time":%q,"exclusive":false,"hostname":"drey-test","username":"drey","pid":1,"uid":0,"gid":0}`,
		"2020-01-01T00:00:00.000000000Z")
	sum := sha256.Sum256([]byte(lock))
	lockID = hex.EncodeToString(sum[:])

	target := serverURL + "/rest/" + repoName + "/locks/" + lockID
	req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(lock))
	if err != nil {
		return "", "", err
	}
	req.SetBasicAuth("agent", token)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("plant lock: status %d", response.StatusCode)
	}
	return filepath.Join(repositoryDir, "locks", lockID), lockID, nil
}

// resticRunner runs the restic CLI with a fixed repository URL and environment.
type resticRunner struct {
	t    *testing.T
	bin  string
	url  string
	home string
	env  []string
}

func (r *resticRunner) run(args ...string) (string, error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	fullArgs := append([]string{"-r", r.url}, args...)
	cmd := exec.CommandContext(ctx, r.bin, fullArgs...)
	cmd.Env = append([]string{"HOME=" + r.home}, r.env...)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	err := cmd.Run()
	return output.String(), err
}

// requireResticVersion skips the test when the installed restic is older than the
// 0.18 release line this integration test targets.
func requireResticVersion(t *testing.T, resticBin string) {
	t.Helper()
	out, err := exec.Command(resticBin, "version").Output()
	if err != nil {
		t.Fatalf("restic version failed: %v", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		t.Fatalf("unexpected restic version output: %q", string(out))
	}
	version := fields[1]
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		t.Fatalf("cannot parse restic version %q", version)
	}
	major, minor := parts[0], parts[1]
	if major != "0" || minor < "18" {
		t.Skipf("restic %s is older than 0.18; skipping integration test", version)
	}
}

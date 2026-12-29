//go:build smoke

package smoke

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The smoke suite uses fixed, throw-away credentials. They never leave the
// temporary data directory created for the test process.
const (
	smokeOwnerUsername = "owner"
	smokeOwnerPassword = "smoke-owner-password-2026"
	smokeMasterKey     = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	smokeRepoPassword  = "smoke-repository-password-2026"

	serverStartTimeout = 30 * time.Second
	serverStopTimeout  = 20 * time.Second
	requestTimeout     = 2 * time.Minute
	asyncTimeout       = 20 * time.Second
	pollInterval       = 50 * time.Millisecond
)

// serverProcess is a real bin/drey-server subprocess listening on an ephemeral
// loopback port. Every test interaction goes through its public HTTP surface.
type serverProcess struct {
	t       *testing.T
	baseURL string
	dataDir string
	// browseRoot is the dedicated DREY_BROWSE_ROOTS allow-list entry for the
	// filesystem tree endpoint. Keeping it inside the test temp directory makes
	// directory browsing deterministic and lets tests prove out-of-root rejection.
	browseRoot string
	// resticBin and the CLI environment are kept on the harness so the test can
	// cross-check the repository with the real restic binary.
	resticBin string

	logs       *syncBuffer
	cmd        *exec.Cmd
	client     *http.Client
	anonClient *http.Client

	exited  chan struct{}
	exitMu  sync.Mutex
	exitErr error

	stopOnce sync.Once
}

// startDreyServer builds neither the server nor the web assets: make smoke-test
// does that first, so the test always exercises the exact compiled binary. The
// owner account is initialized through POST /api/v1/auth/setup and the session
// cookie is kept in the process-local cookiejar.
func startDreyServer(t *testing.T, resticBin string) *serverProcess {
	t.Helper()
	server := startDreyServerWithOptions(t, resticBin, serverStartOptions{})
	server.ensureOwnerSession(t)
	return server
}

// startDreyServerWithEnv is startDreyServer with extra environment variables
// appended after the isolated defaults (for opt-in server flags such as
// DREY_ALLOW_INIT_NONEMPTY_DIR=true).
func startDreyServerWithEnv(t *testing.T, resticBin string, extraEnv ...string) *serverProcess {
	t.Helper()
	server := startDreyServerWithOptions(t, resticBin, serverStartOptions{extraEnv: extraEnv})
	server.ensureOwnerSession(t)
	return server
}

// startDreyServerUninitialized starts the server without creating the owner
// account so auth lifecycle tests can exercise setup/login directly.
func startDreyServerUninitialized(t *testing.T, resticBin string, extraEnv ...string) *serverProcess {
	t.Helper()
	return startDreyServerWithOptions(t, resticBin, serverStartOptions{extraEnv: extraEnv})
}

// startDreyServerWithOptionsSession starts a server with full start options and
// initializes the owner session through the public setup endpoint.
func startDreyServerWithOptionsSession(t *testing.T, resticBin string, opts serverStartOptions) *serverProcess {
	t.Helper()
	server := startDreyServerWithOptions(t, resticBin, opts)
	server.ensureOwnerSession(t)
	return server
}

type serverStartOptions struct {
	extraEnv []string
	// omitDefaultEnv lists default harness environment variable names to drop
	// entirely so security tests can exercise secure-by-default policies
	// (for example external-only hooks or local GitOps repos disabled).
	omitDefaultEnv []string
}

func startDreyServerWithOptions(t *testing.T, resticBin string, opts serverStartOptions) *serverProcess {
	t.Helper()

	root := repositoryRoot(t)
	bin := filepath.Join(root, "bin", "drey-server")
	info, err := os.Stat(bin)
	if err != nil || info.IsDir() {
		t.Fatalf("compiled server %q is missing; run `make build-server` or `make smoke-test` first", bin)
	}

	workDir := t.TempDir()
	dataDir := filepath.Join(workDir, "data")
	homeDir := filepath.Join(workDir, "home")
	cacheDir := filepath.Join(workDir, "restic-cache")
	browseRoot := filepath.Join(workDir, "browse-root")
	for _, dir := range []string{homeDir, cacheDir, browseRoot} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}

	addr := fmt.Sprintf("127.0.0.1:%d", freeLoopbackPort(t))
	logs := &syncBuffer{}
	cmd := exec.Command(bin, "server")
	cmd.Dir = root
	defaultEnv := [][2]string{
		{"DREY_DATA_DIR", dataDir},
		{"DREY_ENCRYPTION_KEY", smokeMasterKey},
		{"DREY_LISTEN_ADDR", addr},
		{"DREY_RESTIC_PATH", resticBin},
		{"DREY_BROWSE_ROOTS", browseRoot},
		{"DREY_LOG_LEVEL", "info"},
		// Safety defaults for the local smoke/e2e fixtures; individual tests
		// can omit or override them to exercise secure defaults.
		{"DREY_HOOK_ALLOWED_HOSTS", "loopback"},
		{"DREY_GITOPS_ALLOW_LOCAL_REPOS", "true"},
		{"HOME", homeDir},
		{"RESTIC_CACHE_DIR", cacheDir},
	}
	omit := make(map[string]struct{}, len(opts.omitDefaultEnv))
	for _, key := range opts.omitDefaultEnv {
		omit[key] = struct{}{}
	}
	override := make(map[string]struct{}, len(opts.extraEnv))
	for _, entry := range opts.extraEnv {
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			override[entry[:idx]] = struct{}{}
		}
	}
	serverEnv := make([]string, 0, len(defaultEnv)+len(opts.extraEnv))
	for _, entry := range defaultEnv {
		if _, skipped := omit[entry[0]]; skipped {
			continue
		}
		if _, replaced := override[entry[0]]; replaced {
			continue
		}
		serverEnv = append(serverEnv, entry[0]+"="+entry[1])
	}
	serverEnv = append(serverEnv, opts.extraEnv...)
	cmd.Env = append(filteredEnv("DREY_", "RESTIC_", "SOPS_", "HOME"), serverEnv...)
	cmd.Stdout = logs
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start drey-server: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	s := &serverProcess{
		t:          t,
		baseURL:    "http://" + addr,
		dataDir:    dataDir,
		browseRoot: browseRoot,
		resticBin:  resticBin,
		logs:       logs,
		cmd:        cmd,
		client:     &http.Client{Timeout: requestTimeout, Jar: jar},
		anonClient: &http.Client{Timeout: requestTimeout},
		exited:     make(chan struct{}),
	}
	go func() {
		err := cmd.Wait()
		s.exitMu.Lock()
		s.exitErr = err
		s.exitMu.Unlock()
		close(s.exited)
	}()
	t.Cleanup(s.stop)

	s.waitHealthy(t)
	return s
}

func (s *serverProcess) ensureOwnerSession(t *testing.T) {
	t.Helper()
	cookie, err := s.loginOrSetupOwner(t, smokeOwnerUsername, smokeOwnerPassword)
	if err != nil {
		t.Fatalf("initialize owner session: %v", err)
	}
	if cookie == "" {
		t.Fatal("initialize owner session did not receive drey_session cookie")
	}
}

// loginOrSetupOwner creates the owner account on a fresh server (setup) or
// signs in when the account already exists (login). It returns the session
// cookie value; the shared cookiejar stores it automatically.
func (s *serverProcess) loginOrSetupOwner(t *testing.T, username, password string) (string, error) {
	t.Helper()
	payload := map[string]any{"username": username, "password": password}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	post := func(path string) (*http.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+path, bytes.NewReader(encoded))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		return s.client.Do(req)
	}
	resp, err := post("/api/v1/auth/setup")
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusConflict {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
		resp, err = post("/api/v1/auth/login")
		if err != nil {
			return "", err
		}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	u, err := http.NewRequest(http.MethodGet, s.baseURL, nil)
	if err != nil {
		return "", err
	}
	for _, cookie := range s.client.Jar.Cookies(u.URL) {
		if cookie.Name == "drey_session" {
			return cookie.Value, nil
		}
	}
	return "", nil
}

func (s *serverProcess) waitHealthy(t *testing.T) {
	t.Helper()
	healthClient := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(serverStartTimeout)
	var lastErr string
	for time.Now().Before(deadline) {
		select {
		case <-s.exited:
			t.Fatalf("drey-server exited before becoming healthy: %v\nserver logs:\n%s", s.exitError(), s.logs.String())
		default:
		}
		resp, err := healthClient.Get(s.baseURL + "/healthz")
		if err != nil {
			lastErr = err.Error()
		} else {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			switch {
			case readErr != nil:
				lastErr = readErr.Error()
			case resp.StatusCode == http.StatusOK:
				return
			default:
				lastErr = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("drey-server did not become healthy within %s: %s\nserver logs:\n%s",
		serverStartTimeout, lastErr, s.logs.String())
}

func (s *serverProcess) exitError() error {
	s.exitMu.Lock()
	defer s.exitMu.Unlock()
	return s.exitErr
}

// stop asks the server for a graceful shutdown and only kills it when the
// graceful path exceeds the shutdown budget.
func (s *serverProcess) stop() {
	s.stopOnce.Do(func() {
		if s.cmd == nil || s.cmd.Process == nil {
			return
		}
		_ = s.cmd.Process.Signal(os.Interrupt)
		select {
		case <-s.exited:
		case <-time.After(serverStopTimeout):
			_ = s.cmd.Process.Kill()
			select {
			case <-s.exited:
			case <-time.After(5 * time.Second):
			}
		}
		if s.t.Failed() {
			s.t.Logf("drey-server logs:\n%s", s.logs.String())
		}
	})
}

type httpResult struct {
	Method string
	Path   string
	Status int
	Header http.Header
	Body   []byte
}

func (r *httpResult) decode(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, dst); err != nil {
		t.Fatalf("decode %s %s body: %v\nbody: %s", r.Method, r.Path, err, truncateBody(r.Body))
	}
}

// request performs one HTTP call. authenticated controls the admin bearer
// token, which is what lets the auth test exercise both 401 and 200 paths.
func (s *serverProcess) request(t *testing.T, method, path string, payload any, authenticated bool) *httpResult {
	t.Helper()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s %s payload: %v", method, path, err)
		}
		body = bytes.NewReader(encoded)
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, body)
	if err != nil {
		t.Fatalf("build %s %s request: %v", method, path, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := s.anonClient
	if authenticated {
		client = s.client
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	buffered, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s response: %v", method, path, err)
	}
	return &httpResult{
		Method: method,
		Path:   path,
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		Body:   buffered,
	}
}

// api performs an authenticated /api/v1 call.
func (s *serverProcess) api(t *testing.T, method, path string, payload any) *httpResult {
	t.Helper()
	return s.request(t, method, path, payload, true)
}

type sseFrame struct {
	Event string
	Data  map[string]any
}

// streamRunEvents follows the SSE stream until the server closes it on a
// terminal event (or the request budget expires).
func (s *serverProcess) streamRunEvents(t *testing.T, runID string) []sseFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.baseURL+"/api/v1/runs/"+runID+"/events", nil)
	if err != nil {
		t.Fatalf("build SSE request: %v", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("GET run events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		t.Fatalf("GET run events status = %d, want 200: %s", resp.StatusCode, truncateBody(body))
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/event-stream") {
		t.Fatalf("SSE Content-Type = %q, want text/event-stream", contentType)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read SSE stream: %v", err)
	}
	frames, err := parseSSE(body)
	if err != nil {
		t.Fatalf("parse SSE stream: %v\n%s", err, truncateBody(body))
	}
	return frames
}

func parseSSE(body []byte) ([]sseFrame, error) {
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)

	var (
		frames []sseFrame
		event  string
		data   []string
	)
	flush := func() error {
		if event == "" && len(data) == 0 {
			return nil
		}
		frame := sseFrame{Event: event}
		if len(data) > 0 {
			payload := strings.Join(data, "\n")
			if err := json.Unmarshal([]byte(payload), &frame.Data); err != nil {
				return fmt.Errorf("event %q data is not JSON: %w", event, err)
			}
		}
		frames = append(frames, frame)
		event = ""
		data = nil
		return nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if err := flush(); err != nil {
				return nil, err
			}
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		case strings.HasPrefix(line, ":"):
			// Comment/keep-alive frame.
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return frames, nil
}

func requireStatus(t *testing.T, res *httpResult, want int) {
	t.Helper()
	if res.Status != want {
		t.Fatalf("%s %s status = %d, want %d\nbody: %s",
			res.Method, res.Path, res.Status, want, truncateBody(res.Body))
	}
}

func requireBodyContains(t *testing.T, res *httpResult, want string) {
	t.Helper()
	if !strings.Contains(strings.ToLower(string(res.Body)), strings.ToLower(want)) {
		t.Fatalf("%s %s body does not contain %q\nbody: %s",
			res.Method, res.Path, want, truncateBody(res.Body))
	}
}

func truncateBody(body []byte) string {
	const limit = 4 << 10
	if len(body) <= limit {
		return string(body)
	}
	return string(body[:limit]) + "…(truncated)"
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback port: %v", err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed; cannot locate the repository root")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("locate repository root at %s: %v", root, err)
	}
	return root
}

// filteredEnv copies the process environment without the variables that could
// leak into (or override) the isolated server/restic setup.
func filteredEnv(dropPrefixes ...string) []string {
	env := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		key := entry
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			key = entry[:idx]
		}
		drop := false
		for _, prefix := range dropPrefixes {
			if key == prefix || strings.HasPrefix(key, prefix) {
				drop = true
				break
			}
		}
		if !drop {
			env = append(env, entry)
		}
	}
	return env
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// requireRestic fails (it does not skip) when the real restic CLI is missing or
// too old: the smoke suite is only meaningful against a real repository.
func requireRestic(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("restic")
	if err != nil {
		t.Fatal("restic binary not found in PATH; the smoke suite requires restic >= 0.18")
	}
	out, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatalf("restic version failed: %v", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		t.Fatalf("unexpected restic version output: %q", string(out))
	}
	parts := strings.Split(fields[1], ".")
	if len(parts) < 2 {
		t.Fatalf("cannot parse restic version %q", fields[1])
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		t.Fatalf("cannot parse restic major version %q", fields[1])
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		t.Fatalf("cannot parse restic minor version %q", fields[1])
	}
	if major == 0 && minor < 18 {
		t.Fatalf("restic %s is too old; the smoke suite requires restic >= 0.18", fields[1])
	}
	return bin
}

// resticCLIEnv returns an isolated HOME/cache for direct restic cross-checks of
// the repository the server created.
func resticCLIEnv(t *testing.T) []string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	cache := filepath.Join(root, "cache")
	for _, dir := range []string{home, cache} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	return []string{
		"HOME=" + home,
		"RESTIC_CACHE_DIR=" + cache,
		"RESTIC_PASSWORD=" + smokeRepoPassword,
	}
}

func runRestic(t *testing.T, bin, repoDir string, env []string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"-r", repoDir}, args...)...)
	cmd.Env = append(filteredEnv("RESTIC_", "HOME"), env...)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		t.Fatalf("restic %s failed: %v\n%s", strings.Join(args, " "), err, output.String())
	}
	return output.String()
}

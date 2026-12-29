package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/version"
)

func runTestCmd(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout io.Writer) error {
	cmd := NewRootCmd(appEnv{
		name:   "drey-server",
		getenv: getenv,
		stdin:  stdin,
		stdout: stdout,
		stderr: io.Discard,
	})
	cmd.SetArgs(args)
	return cmd.ExecuteContext(ctx)
}

func TestDefaultListenAndEnvPrecedence(t *testing.T) {
	t.Parallel()
	if defaultListenAddr != ":8000" {
		t.Fatalf("defaultListenAddr = %q, want :8000", defaultListenAddr)
	}
	cfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	if cfg.listenAddr != ":8000" {
		t.Fatalf("default listenAddr = %q, want :8000", cfg.listenAddr)
	}

	envCfg, err := loadConfigArgs(nil, envMap(map[string]string{
		"DREY_LISTEN_ADDR": "127.0.0.1:9002",
	}))
	if err != nil {
		t.Fatalf("loadConfigArgs(env) error = %v", err)
	}
	if envCfg.listenAddr != "127.0.0.1:9002" {
		t.Fatalf("listenAddr with env = %q, want DREY_LISTEN_ADDR 127.0.0.1:9002", envCfg.listenAddr)
	}

	flagWins, err := loadConfigArgs([]string{"--listen-addr", "127.0.0.1:9003"}, envMap(map[string]string{
		"DREY_LISTEN_ADDR": "127.0.0.1:9002",
	}))
	if err != nil {
		t.Fatalf("loadConfigArgs(flag) error = %v", err)
	}
	if flagWins.listenAddr != "127.0.0.1:9003" {
		t.Fatalf("listenAddr with flag = %q, want 127.0.0.1:9003", flagWins.listenAddr)
	}
}

func TestHealthcheckTargetResolution(t *testing.T) {
	t.Parallel()
	valid := []struct {
		raw  string
		want string
	}{
		{":8000", "http://127.0.0.1:8000/healthz"},
		{"0.0.0.0:8000", "http://127.0.0.1:8000/healthz"},
		{"[::]:8000", "http://127.0.0.1:8000/healthz"},
		{"127.0.0.1:8000", "http://127.0.0.1:8000/healthz"},
		{"[::1]:8000", "http://[::1]:8000/healthz"},
		{"localhost:8000", "http://127.0.0.1:8000/healthz"},
		{"http://127.0.0.1:9000/healthz", "http://127.0.0.1:9000/healthz"},
		{"http://127.0.0.1:9000", "http://127.0.0.1:9000/healthz"},
		{"https://drey.example.com/custom", "https://drey.example.com/custom"},
	}
	for _, tc := range valid {
		got, err := healthcheckTarget(tc.raw)
		if err != nil {
			t.Fatalf("healthcheckTarget(%q) error = %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("healthcheckTarget(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"not-an-address",
		":abc",
		":0",
		":70000",
		"http://",
		"ftp://127.0.0.1:8000",
		"http://user:urlpassword@127.0.0.1:8000",
		"127.0.0.1:8000 extra",
		"drey_ag_secret_token",
	}
	for _, raw := range invalid {
		_, err := healthcheckTarget(raw)
		if err == nil {
			t.Fatalf("healthcheckTarget(%q) error = nil, want error", raw)
		}
		for _, secret := range []string{"urlpassword", "drey_ag_secret_token"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("healthcheckTarget(%q) error leaked %q: %v", raw, secret, err)
			}
		}
	}
}

func TestHealthcheckCommandSuccessAndDispatch(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if err := runHealthcheck(context.Background(), server.URL+"/healthz", time.Second); err != nil {
		t.Fatalf("runHealthcheck(success) error = %v", err)
	}
	var out bytes.Buffer
	if err := runTestCmd(context.Background(), []string{"healthcheck", "--addr", server.URL + "/healthz"}, envMap(nil), strings.NewReader(""), &out); err != nil {
		t.Fatalf("healthcheck error = %v", err)
	}

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host := parsed.Host
	if err := runTestCmd(context.Background(), []string{"healthcheck"}, envMap(map[string]string{
		"DREY_LISTEN_ADDR": host,
	}), strings.NewReader(""), &out); err != nil {
		t.Fatalf("healthcheck DREY_LISTEN_ADDR error = %v", err)
	}
}

func TestHealthcheckAddressPrecedence(t *testing.T) {
	t.Parallel()
	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okServer.Close()
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failServer.Close()
	okHost := strings.TrimPrefix(okServer.URL, "http://")
	failHost := strings.TrimPrefix(failServer.URL, "http://")

	// --addr flag wins over env.
	if err := runTestCmd(context.Background(), []string{"healthcheck", "--addr", okHost}, envMap(map[string]string{
		"DREY_LISTEN_ADDR": failHost,
	}), strings.NewReader(""), io.Discard); err != nil {
		t.Fatalf("healthcheck flag precedence error = %v", err)
	}
}

func TestHealthcheckFailureNon200TimeoutAndNoSecretLeak(t *testing.T) {
	t.Parallel()
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("sensitive response body should not be logged"))
	}))
	defer failServer.Close()

	const secretToken = "drey_ag_health_secret_token"
	const repoPass = "health-restic-secret-password"
	err := runTestCmd(context.Background(), []string{"healthcheck", "--addr", failServer.URL + "/healthz"}, envMap(map[string]string{
		"DREY_AGENT_TOKEN":     secretToken,
		"RESTIC_PASSWORD":      repoPass,
		"RESTIC_REST_PASSWORD": "health-rest-secret",
	}), strings.NewReader(""), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("healthcheck non-200 error = %v, want 503", err)
	}
	for _, secret := range []string{secretToken, repoPass, "health-rest-secret", "sensitive response body"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("healthcheck error leaked %q: %v", secret, err)
		}
	}

	block := make(chan struct{})
	slowServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(block)
		slowServer.Close()
	}()
	start := time.Now()
	err = runHealthcheck(context.Background(), slowServer.URL+"/healthz", 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("healthcheck timeout error = %v, want timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("healthcheck timeout took too long: %v", elapsed)
	}

	// Invalid listen env must fail cleanly without echoing the invalid value.
	err = runTestCmd(context.Background(), []string{"healthcheck"}, envMap(map[string]string{
		"DREY_LISTEN_ADDR": secretToken,
	}), strings.NewReader(""), io.Discard)
	if err == nil {
		t.Fatal("healthcheck with invalid address should fail")
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("healthcheck invalid address error leaked env: %v", err)
	}
}

func TestHealthcheckDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect} {
		redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/healthz", status)
		}))
		err := runHealthcheck(context.Background(), redirect.URL+"/healthz", time.Second)
		redirect.Close()
		want := fmt.Sprintf("unexpected HTTP status %d", status)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("status %d redirect error = %v, want %q", status, err, want)
		}
	}
	if hits := targetHits.Load(); hits != 0 {
		t.Fatalf("redirect target received %d request(s), want 0", hits)
	}
}

func TestServerVersionFlag(t *testing.T) {
	t.Parallel()
	want := version.Info("drey-server") + "\n"
	for _, args := range [][]string{{"--version"}, {"-v"}, {"version"}} {
		var out bytes.Buffer
		err := runTestCmd(context.Background(), args, envMap(map[string]string{
			"DREY_PUBLIC_URL": "not-a-valid-url",
		}), strings.NewReader(""), &out)
		if err != nil {
			t.Fatalf("runTestCmd(%v) error = %v", args, err)
		}
		if out.String() != want {
			t.Fatalf("runTestCmd(%v) = %q, want %q", args, out.String(), want)
		}
	}
	if err := runTestCmd(context.Background(), []string{"--version", "extra"}, envMap(nil), strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("runTestCmd(--version extra) error = nil, want usage error")
	}
}

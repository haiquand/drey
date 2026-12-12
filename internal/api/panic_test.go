package api

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
)

// captureStderr redirects os.Stderr for the duration of fn and returns what was
// written. Tests in this package run sequentially, so the swap is safe.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stderr
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error = %v", err)
	}
	os.Stderr = writer
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	fn()
	os.Stderr = original
	_ = writer.Close()
	return <-done
}

// TestHTTPHandlerPanicDoesNotLeakSecrets covers the synchronous handlers that
// call restic while holding the plaintext repository password. A panic there
// must produce a generic 500 and must never print the panic value or a stack
// trace to the log or to stderr.
func TestHTTPHandlerPanicDoesNotLeakSecrets(t *testing.T) {
	t.Run("repository init panic", func(t *testing.T) {
		logs := &syncBuffer{}
		env := newTestEnv(t, func(cfg *Config) {
			cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		})
		const password = "http-init-panic-password"
		env.restic.panicInit = "restic init exploded with " + password

		var rec *httptestRecorder
		stderr := captureStderr(t, func() {
			response := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
				"name":     "panic-init",
				"type":     "local",
				"location": "/srv/restic/panic-init",
				"origin":   "init",
				"password": password,
			})
			rec = &httptestRecorder{code: response.Code, body: response.Body.String()}
		})

		if rec.code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.code)
		}
		if !strings.Contains(rec.body, `"code":"internal_error"`) {
			t.Fatalf("body = %s, want a JSON internal_error", rec.body)
		}
		assertNoSecret(t, "response body", rec.body, password)

		logged := logs.String()
		assertNoSecret(t, "log output", logged, password)
		if !strings.Contains(logged, "panic while serving request") {
			t.Fatalf("log output = %s, want the generic panic entry", logged)
		}
		if strings.Contains(logged, "goroutine") || strings.Contains(logged, "runtime/debug") {
			t.Fatalf("log output contains a stack trace: %s", logged)
		}
		assertNoSecret(t, "stderr", stderr, password)
		if strings.Contains(stderr, "goroutine") || strings.Contains(stderr, "panic:") {
			t.Fatalf("stderr contains a raw panic/stack trace: %s", stderr)
		}
	})

	t.Run("snapshots panic", func(t *testing.T) {
		logs := &syncBuffer{}
		env := newTestEnv(t, func(cfg *Config) {
			cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		})
		const password = "http-snapshot-panic-password"
		repository := env.createRepositoryViaStore("panic-snapshots", "/srv/restic/panic-snapshots", password)
		env.restic.panicSnapshots = "snapshots exploded with " + password

		var rec *httptestRecorder
		stderr := captureStderr(t, func() {
			response := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
			rec = &httptestRecorder{code: response.Code, body: response.Body.String()}
		})

		if rec.code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.code)
		}
		assertNoSecret(t, "response body", rec.body, password)
		assertNoSecret(t, "log output", logs.String(), password)
		assertNoSecret(t, "stderr", stderr, password)
		if strings.Contains(stderr, "panic:") {
			t.Fatalf("stderr contains a raw panic value: %s", stderr)
		}
	})
}

// httptestRecorder keeps the status and body of a rendered response.
type httptestRecorder struct {
	code int
	body string
}

func assertNoSecret(t *testing.T, kind, output, secret string) {
	t.Helper()
	if strings.Contains(output, secret) {
		t.Fatalf("%s leaks the password: %s", kind, output)
	}
}

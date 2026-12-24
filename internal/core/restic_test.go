package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	fakeResticEnv          = "DREY_TEST_FAKE_RESTIC"
	fakeResticChildEnv     = "DREY_TEST_FAKE_RESTIC_CHILD"
	fakeResticGateEnv      = "DREY_TEST_FAKE_RESTIC_GATE"
	fakeResticPassword     = "fake-restic-s3cr3t-value"
	fakeResticRESTPassword = "fake-restic-rest-basic-s3cr3t-value"
)

// TestResticHelperProcess is re-executed by the tests with a fake repository
// URL. It behaves like a small restic binary for deterministic unit tests.
func TestResticHelperProcess(t *testing.T) {
	if os.Getenv(fakeResticEnv) != "1" {
		return
	}
	args := os.Args
	sep := -1
	for i, arg := range args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep < 0 {
		return
	}
	os.Exit(fakeResticMain(args[sep+1:]))
}

func TestResticChildProcess(t *testing.T) {
	if os.Getenv(fakeResticChildEnv) != "1" {
		return
	}
	// Keep stderr open until the parent process group is torn down.
	time.Sleep(30 * time.Second)
}

func fakeResticMain(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "fake restic: missing command")
		return 2
	}
	repository := os.Getenv("RESTIC_REPOSITORY")
	password := os.Getenv("RESTIC_PASSWORD")
	if password != fakeResticPassword {
		fmt.Fprintln(os.Stderr, "fake restic: RESTIC_PASSWORD was not passed via env")
		return 42
	}
	for _, arg := range args {
		if strings.Contains(arg, fakeResticPassword) {
			fmt.Fprintln(os.Stderr, "fake restic: password appeared in command arguments")
			return 43
		}
	}

	op := args[0]
	switch repository {
	case "fake://init-ok":
		if op != "init" {
			return 44
		}
		fmt.Println(`{"message_type":"initialized","id":"fake-repository-id"}`)
		return 0
	case "fake://snapshots-ok":
		if op != "snapshots" {
			return 44
		}
		fmt.Println(`[{"time":"2024-01-02T03:04:05Z","paths":["/data"],"hostname":"host-a","tags":["daily"],"id":"snap-1","short_id":"snap-1"}]`)
		return 0
	case "fake://key-passwd-ok":
		if op != "key" || len(args) < 2 || args[1] != "passwd" {
			return 44
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			fmt.Fprintln(os.Stderr, "fake restic: missing new password on stdin")
			return 45
		}
		if strings.TrimSpace(line) != "new-fake-secret" {
			fmt.Fprintln(os.Stderr, "fake restic: unexpected new password on stdin")
			return 46
		}
		fmt.Printf("saved new key old=%s new=%s\n", password, strings.TrimSpace(line))
		return 0
	case "fake://key-passwd-fail":
		if op != "key" || len(args) < 2 || args[1] != "passwd" {
			return 44
		}
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Fprintf(os.Stderr, "Fatal: key rotation failed old=%s new=%s\n", password, strings.TrimSpace(line))
		return 1
	case "fake://snapshots-empty":
		if op != "snapshots" {
			return 44
		}
		return 0
	case "fake://backup-progress":
		if op != "backup" {
			return 44
		}
		fmt.Println(`{"message_type":"status","percent_done":0.5,"total_files":2,"files_done":1,"total_bytes":100,"bytes_done":50,"current_files":["/data/a"]}`)
		if gate := os.Getenv(fakeResticGateEnv); gate != "" {
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(gate); err == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		} else {
			time.Sleep(150 * time.Millisecond)
		}
		fmt.Println(`{"message_type":"summary","files_new":1,"files_unmodified":1,"total_files_processed":2,"total_bytes_processed":100,"snapshot_id":"snap-stream"}`)
		return 0
	case "fake://backup-exit3":
		if op != "backup" {
			return 44
		}
		fmt.Println(`{"message_type":"status","percent_done":0.75,"total_files":2,"files_done":1}`)
		fmt.Printf("{\"message_type\":\"error\",\"error\":{\"message\":\"could not read a file using password %s\"},\"during\":\"archival\",\"item\":\"/data/secret\"}\n", password)
		fmt.Println(`{"message_type":"summary","files_new":1,"files_unmodified":1,"total_files_processed":2,"total_bytes_processed":100,"snapshot_id":"snap-warn"}`)
		fmt.Fprintf(os.Stderr, "warning: unable to read /data/secret (password=%s)\n", password)
		return 3
	case "fake://backup-locked":
		if op != "backup" {
			return 44
		}
		fmt.Fprintf(os.Stderr, "Fatal: unable to create lock in backend: repository is already locked exclusively by PID 123 on host (password=%s)\n", password)
		return 1
	case "fake://backup-lock-exit11":
		if op != "backup" {
			return 44
		}
		return 11
	case "fake://backup-lock-json":
		if op != "backup" {
			return 44
		}
		fmt.Println(`{"message_type":"error","error":{"message":"unable to create lock in backend: repository is already locked"}}`)
		return 1
	case "fake://check-locked":
		if op != "check" {
			return 44
		}
		fmt.Fprintln(os.Stderr, "repository is already locked; remove the stale lock with unlock")
		return 1
	case "fake://backup-cancel":
		if op != "backup" {
			return 44
		}
		fmt.Println(`{"message_type":"status","percent_done":0.1,"total_files":10,"files_done":1}`)
		time.Sleep(5 * time.Second)
		return 0
	case "fake://backup-cancel-child":
		if op != "backup" {
			return 44
		}
		child := exec.Command(os.Args[0], "-test.run=TestResticChildProcess")
		child.Env = append(os.Environ(), fakeResticChildEnv+"=1")
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "fake restic: start child: %v\n", err)
			return 45
		}
		fmt.Println(`{"message_type":"status","percent_done":0.1,"total_files":10,"files_done":1}`)
		time.Sleep(30 * time.Second)
		_ = child.Process.Kill()
		return 0
	case "fake://backup-oversized-line":
		if op != "backup" {
			return 44
		}
		_, _ = fmt.Fprint(os.Stdout, strings.Repeat("x", maxJSONLineBytes+1024))
		time.Sleep(30 * time.Second)
		return 0
	case "fake://backup-bad-json":
		if op != "backup" {
			return 44
		}
		fmt.Println(`this is not json`)
		return 0
	case "fake://restore-ok":
		if op != "restore" {
			return 44
		}
		fmt.Println(`{"message_type":"summary","total_files":2,"files_restored":2,"total_bytes":10,"bytes_restored":10}`)
		return 0
	case "fake://check-ok":
		if op != "check" {
			return 44
		}
		fmt.Println("no errors were found")
		return 0
	case "fake://forget-ok":
		if op != "forget" {
			return 44
		}
		fmt.Println(`[]`)
		return 0
	case "fake://forget-args":
		if op != "forget" {
			return 44
		}
		required := map[string]string{
			"--keep-last": "7", "--keep-hourly": "2", "--keep-daily": "3",
			"--keep-weekly": "4", "--keep-monthly": "5", "--keep-yearly": "6",
			"--keep-within": "30d", "--tag": "nightly", "--host": "host-a",
		}
		for flag, value := range required {
			found := false
			for i := 0; i+1 < len(args); i++ {
				if args[i] == flag && args[i+1] == value {
					found = true
					break
				}
			}
			if !found {
				fmt.Fprintf(os.Stderr, "missing forget argument %s=%s\n", flag, value)
				return 44
			}
		}
		hasPrune, hasDryRun := false, false
		for _, arg := range args {
			switch arg {
			case "--prune":
				hasPrune = true
			case "--dry-run":
				hasDryRun = true
			}
		}
		if !hasPrune || !hasDryRun {
			fmt.Fprintln(os.Stderr, "missing forget prune/dry-run flags")
			return 44
		}
		fmt.Println(`[]`)
		return 0
	case "fake://forget-locked":
		if op != "forget" {
			return 44
		}
		fmt.Fprintln(os.Stderr, "unable to create lock in backend: repository is already locked")
		return 1
	case "fake://unlock-ok":
		if op != "unlock" {
			return 44
		}
		fmt.Println("successfully removed locks")
		return 0
	case "fake://ls-ok":
		if op != "ls" {
			return 44
		}
		fmt.Println(`{"struct_type":"snapshot","message_type":"snapshot","id":"snap-1"}`)
		fmt.Println(`{"struct_type":"node","name":"a.txt","type":"file","path":"/data/a.txt","size":6,"mode":420,"mtime":"2024-01-02T03:04:05Z","uid":1000,"gid":1000}`)
		fmt.Println(`{"struct_type":"node","name":"sub","type":"dir","path":"/data/sub","mode":2147484141,"mtime":"2024-01-02T03:04:06Z","uid":1000,"gid":1000}`)
		return 0
	case "fake://ls-bad-json":
		if op != "ls" {
			return 44
		}
		fmt.Println(`not json`)
		return 0
	case "fake://ls-cancel":
		if op != "ls" {
			return 44
		}
		fmt.Println(`{"struct_type":"node","name":"a.txt","type":"file","path":"/data/a.txt"}`)
		time.Sleep(5 * time.Second)
		return 0
	case "fake://ls-fatal":
		if op != "ls" {
			return 44
		}
		fmt.Fprintf(os.Stderr, "fatal: ls failed with password=%s\n", password)
		return 1
	case "fake://dump-ok":
		if op != "dump" {
			return 44
		}
		fmt.Print("dumped-content")
		return 0
	case "fake://dump-zip":
		if op != "dump" {
			return 44
		}
		hasArchive := false
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--archive" && args[i+1] == "zip" {
				hasArchive = true
			}
		}
		if !hasArchive {
			fmt.Fprintln(os.Stderr, "fake restic: missing --archive zip")
			return 44
		}
		fmt.Print("zip-content")
		return 0
	case "fake://dump-cancel":
		if op != "dump" {
			return 44
		}
		fmt.Print("partial-content")
		time.Sleep(5 * time.Second)
		return 0
	case "fake://dump-fatal":
		if op != "dump" {
			return 44
		}
		fmt.Fprintf(os.Stderr, "fatal: dump failed with password=%s\n", password)
		return 1
	case "fake://backup-rest-secret-leak":
		if op != "backup" {
			return 44
		}
		restPassword := os.Getenv("RESTIC_REST_PASSWORD")
		if restPassword != fakeResticRESTPassword {
			fmt.Fprintln(os.Stderr, "fake restic: RESTIC_REST_PASSWORD was not passed via env")
			return 47
		}
		fmt.Printf(`{"message_type":"status","percent_done":0.25,"total_files":1,"files_done":0,"current_files":["/data/%s"]}`+"\n", restPassword)
		fmt.Printf(`{"message_type":"error","error":{"message":"could not read /data/%s using %s"},"during":"archival","item":"%s"}`+"\n", restPassword, restPassword, restPassword)
		fmt.Println(`{"message_type":"summary","files_new":1,"total_files_processed":1,"total_bytes_processed":8,"snapshot_id":"snap-rest"}`)
		fmt.Fprintf(os.Stderr, "stderr failure with rest secret=%s\n", restPassword)
		return 1
	case "fake://fatal":
		if op != "backup" {
			return 44
		}
		fmt.Fprintf(os.Stderr, "fatal: unable to open repository with password=%s\n", password)
		return 1
	default:
		fmt.Fprintf(os.Stderr, "fake restic: unknown repository %q\n", repository)
		return 2
	}
}

func newFakeRunner(t *testing.T) *Runner {
	t.Helper()
	return NewRunner(RunnerConfig{
		ResticPath: os.Args[0],
		PrefixArgs: []string{"-test.run=TestResticHelperProcess", "--"},
		Env:        []string{fakeResticEnv + "=1"},
	})
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func fakeRepo(location string) Repository {
	return Repository{Location: location, Password: fakeResticPassword}
}

func TestBackupStreamsJSONProgressAndSummary(t *testing.T) {
	t.Parallel()
	gate := filepath.Join(t.TempDir(), "release")
	runner := NewRunner(RunnerConfig{
		ResticPath: os.Args[0],
		PrefixArgs: []string{"-test.run=TestResticHelperProcess", "--"},
		Env:        []string{fakeResticEnv + "=1", fakeResticGateEnv + "=" + gate},
	})
	sub := runner.EventBus().SubscribeBuffer(testContext(t), 128)
	defer sub.Close()

	ctx := testContext(t)
	done := make(chan struct{})
	var result *BackupResult
	var backupErr error
	go func() {
		result, backupErr = runner.Backup(ctx, fakeRepo("fake://backup-progress"), BackupOptions{
			RunID: "run-stream",
			Paths: []string{"/data"},
			Tags:  []string{"daily"},
		})
		close(done)
	}()

	var progress *Progress
	deadline := time.After(5 * time.Second)
	for progress == nil {
		select {
		case ev := <-sub.Events():
			if ev.Type == EventRunProgress {
				progress = ev.Progress
			}
		case <-deadline:
			t.Fatal("timed out waiting for streamed progress event")
		}
	}
	if progress.PercentDone != 0.5 || progress.FilesDone != 1 {
		t.Fatalf("unexpected progress: %+v", progress)
	}

	// The helper blocks on the gate file after writing progress. Receiving it
	// here proves the runner streams rather than buffering until process exit.
	select {
	case <-done:
		t.Fatal("backup returned before its gated summary was written")
	default:
	}
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatalf("write gate file error = %v", err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for backup to finish")
	}
	if backupErr != nil {
		t.Fatalf("Backup() error = %v", backupErr)
	}
	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, want %q", result.Status, StatusCompleted)
	}
	if result.SnapshotID != "snap-stream" {
		t.Fatalf("snapshot ID = %q, want snap-stream", result.SnapshotID)
	}
	if result.Summary == nil || result.Summary.TotalFilesProcessed != 2 {
		t.Fatalf("unexpected summary: %+v", result.Summary)
	}
	if result.Progress == nil || result.Progress.PercentDone != 0.5 {
		t.Fatalf("result progress = %+v", result.Progress)
	}

	var sawSummary, sawCompleted bool
	for {
		select {
		case ev := <-sub.Events():
			if ev.RunID != "run-stream" {
				t.Fatalf("event run ID = %q", ev.RunID)
			}
			switch ev.Type {
			case EventRunSummary:
				sawSummary = true
				if ev.Summary == nil || ev.Summary.SnapshotID != "snap-stream" {
					t.Fatalf("summary event = %+v", ev.Summary)
				}
			case EventRunCompleted:
				sawCompleted = true
				if ev.Status != StatusCompleted {
					t.Fatalf("completed event status = %q", ev.Status)
				}
			}
		default:
			goto drained
		}
	}
drained:
	if !sawSummary || !sawCompleted {
		t.Fatalf("events missing summary/completed: summary=%v completed=%v", sawSummary, sawCompleted)
	}
}

func TestBackupExitCode3IsCompletedWithWarnings(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	sub := runner.EventBus().SubscribeBuffer(testContext(t), 128)
	defer sub.Close()

	result, err := runner.Backup(testContext(t), fakeRepo("fake://backup-exit3"), BackupOptions{
		RunID: "run-warn",
		Paths: []string{"/data"},
	})
	if err != nil {
		t.Fatalf("Backup() error = %v, want nil for exit code 3", err)
	}
	if result.Status != StatusCompletedWithWarnings {
		t.Fatalf("status = %q, want %q", result.Status, StatusCompletedWithWarnings)
	}
	if result.ExitCode != 3 {
		t.Fatalf("exit code = %d, want 3", result.ExitCode)
	}
	if result.SnapshotID != "snap-warn" {
		t.Fatalf("snapshot ID = %q, want snap-warn", result.SnapshotID)
	}
	if result.Summary == nil || result.Summary.SnapshotID != "snap-warn" {
		t.Fatalf("summary = %+v", result.Summary)
	}
	if len(result.Warnings) == 0 {
		t.Fatal("expected warning metadata")
	}
	if strings.Contains(result.Output, fakeResticPassword) {
		t.Fatal("result output leaked the password")
	}
	for _, w := range result.Warnings {
		text := w.Message + w.During + w.Item
		if strings.Contains(text, fakeResticPassword) {
			t.Fatalf("warning leaked the password: %+v", w)
		}
	}

	var completed *Event
	for {
		select {
		case ev := <-sub.Events():
			if ev.Type == EventRunCompleted {
				e := ev
				completed = &e
			}
			if strings.Contains(ev.Error, fakeResticPassword) || strings.Contains(ev.Message, fakeResticPassword) {
				t.Fatalf("event leaked the password: %+v", ev)
			}
			for _, w := range ev.Warnings {
				if strings.Contains(w.Message, fakeResticPassword) || strings.Contains(w.Item, fakeResticPassword) {
					t.Fatalf("event warning leaked the password: %+v", w)
				}
			}
		default:
			goto drained
		}
	}
drained:
	if completed == nil {
		t.Fatal("missing completed event")
	}
	if completed.Status != StatusCompletedWithWarnings || completed.SnapshotID != "snap-warn" {
		t.Fatalf("completed event = %+v", completed)
	}
	if completed.Error != "" {
		t.Fatalf("completed event unexpectedly has error: %q", completed.Error)
	}
}

func TestBackupContextCancellation(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	sub := runner.EventBus().SubscribeBuffer(testContext(t), 128)
	defer sub.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type outcome struct {
		result *BackupResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := runner.Backup(ctx, fakeRepo("fake://backup-cancel"), BackupOptions{Paths: []string{"/data"}})
		done <- outcome{result: result, err: err}
	}()

	progressDeadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-sub.Events():
			if ev.Type == EventRunProgress {
				cancel()
				goto canceled
			}
		case <-progressDeadline:
			t.Fatal("timed out waiting for fake restic progress event before cancel")
		}
	}

canceled:
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("Backup() error = %v, want context.Canceled", got.err)
		}
		if got.result == nil || got.result.Status != StatusFailed {
			t.Fatalf("result = %+v, want failed result", got.result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Backup() did not return after context cancellation")
	}

	sawFailed := false
	for {
		select {
		case ev := <-sub.Events():
			if ev.Type == EventRunFailed {
				sawFailed = true
			}
		default:
			goto drained
		}
	}
drained:
	if !sawFailed {
		t.Fatal("missing run.failed event after cancellation")
	}
}

func TestBackupContextCancellationKillsChildProcessGroup(t *testing.T) {
	t.Parallel()
	if !commandProcessGroupIsolation {
		t.Skip("process-group teardown is not supported on this platform")
	}

	runner := newFakeRunner(t)
	sub := runner.EventBus().SubscribeBuffer(testContext(t), 128)
	defer sub.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type outcome struct {
		result *BackupResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := runner.Backup(ctx, fakeRepo("fake://backup-cancel-child"), BackupOptions{Paths: []string{"/data"}})
		done <- outcome{result: result, err: err}
	}()

	progressDeadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-sub.Events():
			if ev.Type == EventRunProgress {
				goto started
			}
		case <-progressDeadline:
			t.Fatal("timed out waiting for fake restic child process to start")
		}
	}

started:
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("Backup() error = %v, want context.Canceled", got.err)
		}
		if got.result == nil || got.result.Status != StatusFailed {
			t.Fatalf("result = %+v, want failed result", got.result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Backup() did not return promptly after killing the child process group")
	}

	sawFailed := false
	for {
		select {
		case ev := <-sub.Events():
			if ev.Type == EventRunFailed {
				sawFailed = true
			}
		default:
			goto drained
		}
	}
drained:
	if !sawFailed {
		t.Fatal("missing run.failed event after child process group teardown")
	}
}

func TestBackupOversizedLineKillsCommandAndReturns(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	sub := runner.EventBus().SubscribeBuffer(testContext(t), 128)
	defer sub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	type outcome struct {
		result *BackupResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := runner.Backup(ctx, fakeRepo("fake://backup-oversized-line"), BackupOptions{Paths: []string{"/data"}})
		done <- outcome{result: result, err: err}
	}()

	select {
	case got := <-done:
		if got.err == nil {
			t.Fatal("Backup() error = nil, want oversized-line failure")
		}
		if !strings.Contains(got.err.Error(), "read restic output") {
			t.Fatalf("Backup() error = %v, want scanner read failure", got.err)
		}
		if got.result == nil || got.result.Status != StatusFailed {
			t.Fatalf("result = %+v, want failed result", got.result)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("Backup() hung after oversized restic output line")
	}

	sawFailed := false
	for {
		select {
		case ev := <-sub.Events():
			if ev.Type == EventRunFailed {
				sawFailed = true
			}
		default:
			goto drained
		}
	}
drained:
	if !sawFailed {
		t.Fatal("missing run.failed event after oversized output line")
	}
}

func TestExternalLockConflictIsTypedAndSanitized(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		run  func(*Runner) (*BackupResult, error)
	}{
		{"stderr", func(runner *Runner) (*BackupResult, error) {
			return runner.Backup(testContext(t), fakeRepo("fake://backup-locked"), BackupOptions{
				RunID: "run-lock", Paths: []string{"/data"},
			})
		}},
		{"stdout JSON", func(runner *Runner) (*BackupResult, error) {
			return runner.Backup(testContext(t), fakeRepo("fake://backup-lock-json"), BackupOptions{
				RunID: "run-lock-json", Paths: []string{"/data"},
			})
		}},
		{"exit code 11", func(runner *Runner) (*BackupResult, error) {
			return runner.Backup(testContext(t), fakeRepo("fake://backup-lock-exit11"), BackupOptions{
				RunID: "run-lock-11", Paths: []string{"/data"},
			})
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runner := newFakeRunner(t)
			result, err := test.run(runner)
			if err == nil {
				t.Fatal("Backup() error = nil, want external lock error")
			}
			if !errors.Is(err, ErrExternalLock) || !IsExternalLockError(err) {
				t.Fatalf("error = %v, want ErrExternalLock", err)
			}
			var lockErr *ExternalLockError
			if !errors.As(err, &lockErr) {
				t.Fatalf("error type = %T, want *ExternalLockError", err)
			}
			if lockErr.Operation != OperationBackup {
				t.Fatalf("operation = %q, want backup", lockErr.Operation)
			}
			if !strings.Contains(err.Error(), "another restic process") ||
				!strings.Contains(err.Error(), "/unlock") {
				t.Fatalf("error lacks actionable lock guidance: %v", err)
			}
			if strings.Contains(err.Error(), fakeResticPassword) || strings.Contains(lockErr.Stderr, fakeResticPassword) {
				t.Fatalf("lock error leaked password: %v", err)
			}
			if result == nil || result.Status != StatusFailed {
				t.Fatalf("result = %+v, want failed", result)
			}
		})
	}
}

func TestCheckDetectsExternalLock(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	_, err := runner.Check(testContext(t), fakeRepo("fake://check-locked"), CheckOptions{RunID: "run-check-lock"})
	if !errors.Is(err, ErrExternalLock) {
		t.Fatalf("Check() error = %v, want ErrExternalLock", err)
	}
}

func TestExternalLockNeverRunsUnlockAutomatically(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	sub := runner.EventBus().SubscribeRun(testContext(t), "run-lock-no-auto", 64)
	defer sub.Close()

	_, err := runner.Backup(testContext(t), fakeRepo("fake://backup-locked"), BackupOptions{
		RunID: "run-lock-no-auto", Paths: []string{"/data"},
	})
	if !errors.Is(err, ErrExternalLock) {
		t.Fatalf("Backup() error = %v, want ErrExternalLock", err)
	}
	for {
		select {
		case ev := <-sub.Events():
			if ev.Operation == OperationUnlock {
				t.Fatal("runner automatically attempted restic unlock")
			}
		default:
			return
		}
	}
}

func TestIsExternalLockOutputPatterns(t *testing.T) {
	t.Parallel()
	for _, output := range []string{
		"repository is already locked",
		"Fatal: unable to create lock in backend",
		"failed to lock repository",
		"lock file already exists",
		"please remove the stale lock",
		"run `unlock` to remove old locks",
	} {
		if !IsExternalLockOutput(output) {
			t.Fatalf("IsExternalLockOutput(%q) = false, want true", output)
		}
	}
	for _, output := range []string{"", "no errors were found", "incorrect password", "repository is not locked; no need to unlock"} {
		if IsExternalLockOutput(output) {
			t.Fatalf("IsExternalLockOutput(%q) = true, want false", output)
		}
	}
}

func TestBackupRedactsPasswordFromError(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	result, err := runner.Backup(testContext(t), fakeRepo("fake://fatal"), BackupOptions{Paths: []string{"/data"}})
	if err == nil {
		t.Fatal("Backup() error = nil, want failure")
	}
	var exitErr *ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("error type = %T, want *ExitError", err)
	}
	if exitErr.ExitCode != 1 {
		t.Fatalf("exit code = %d, want 1", exitErr.ExitCode)
	}
	if strings.Contains(err.Error(), fakeResticPassword) {
		t.Fatalf("error leaked password: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("error did not redact password: %v", err)
	}
	if result == nil || result.Status != StatusFailed {
		t.Fatalf("result = %+v, want failed", result)
	}
	if strings.Contains(result.Output, fakeResticPassword) {
		t.Fatal("result output leaked password")
	}
}

func TestBackupMalformedJSONFails(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	result, err := runner.Backup(testContext(t), fakeRepo("fake://backup-bad-json"), BackupOptions{Paths: []string{"/data"}})
	if err == nil {
		t.Fatal("Backup() error = nil, want parse failure")
	}
	if !strings.Contains(err.Error(), "parse restic JSON") {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil || result.Status != StatusFailed {
		t.Fatalf("result = %+v, want failed", result)
	}
}

func TestInitParsesJSON(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	result, err := runner.Init(testContext(t), fakeRepo("fake://init-ok"), InitOptions{})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if result.Status != StatusCompleted || result.ExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	if result.RepositoryID != "fake-repository-id" {
		t.Fatalf("repository ID = %q", result.RepositoryID)
	}
	if result.RunID == "" {
		t.Fatal("RunID is empty")
	}
}

func TestVerifyExistingAndSnapshots(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	repo := fakeRepo("fake://snapshots-ok")

	verify, err := runner.VerifyExisting(testContext(t), repo, VerifyOptions{RunID: "run-verify"})
	if err != nil {
		t.Fatalf("VerifyExisting() error = %v", err)
	}
	if verify.Status != StatusCompleted {
		t.Fatalf("verify status = %q", verify.Status)
	}
	if verify.Operation != OperationVerifyExisting {
		t.Fatalf("verify operation = %q", verify.Operation)
	}
	if verify.SnapshotCount != 1 || len(verify.Snapshots) != 1 {
		t.Fatalf("verify snapshots = %+v", verify.Snapshots)
	}
	if verify.Snapshots[0].ID != "snap-1" || verify.Snapshots[0].Hostname != "host-a" {
		t.Fatalf("snapshot = %+v", verify.Snapshots[0])
	}

	snapshots, err := runner.Snapshots(testContext(t), repo, SnapshotsOptions{RunID: "run-snapshots"})
	if err != nil {
		t.Fatalf("Snapshots() error = %v", err)
	}
	if snapshots.Operation != OperationSnapshots || len(snapshots.Snapshots) != 1 {
		t.Fatalf("snapshots result = %+v", snapshots)
	}
	if len(snapshots.Snapshots[0].Tags) != 1 || snapshots.Snapshots[0].Tags[0] != "daily" {
		t.Fatalf("snapshot tags = %+v", snapshots.Snapshots[0].Tags)
	}
}

func TestRestoreParsesSummary(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	result, err := runner.Restore(testContext(t), fakeRepo("fake://restore-ok"), RestoreOptions{
		RunID:      "run-restore",
		SnapshotID: "snap-1",
		Target:     "/restore",
	})
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if result.Status != StatusCompleted || result.SnapshotID != "snap-1" {
		t.Fatalf("result = %+v", result)
	}
	if result.Summary == nil || result.Summary.FilesRestored != 2 || result.Summary.BytesRestored != 10 {
		t.Fatalf("summary = %+v", result.Summary)
	}
}

func TestCheckAndUnlock(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)

	check, err := runner.Check(testContext(t), fakeRepo("fake://check-ok"), CheckOptions{RunID: "run-check"})
	if err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if check.Status != StatusCompleted || !strings.Contains(check.Output, "no errors were found") {
		t.Fatalf("check result = %+v", check)
	}

	unlock, err := runner.Unlock(testContext(t), fakeRepo("fake://unlock-ok"), UnlockOptions{RunID: "run-unlock"})
	if err != nil {
		t.Fatalf("Unlock() error = %v", err)
	}
	if unlock.Status != StatusCompleted || !strings.Contains(unlock.Output, "successfully removed locks") {
		t.Fatalf("unlock result = %+v", unlock)
	}
}

func TestForgetBuildsRetentionArgs(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	repo := fakeRepo("fake://forget-args")
	opts := ForgetOptions{
		RunID: "run-forget-args", KeepLast: 7, KeepHourly: 2, KeepDaily: 3,
		KeepWeekly: 4, KeepMonthly: 5, KeepYearly: 6, KeepWithin: "30d",
		Tags: []string{"nightly"}, Host: "host-a", Prune: true, DryRun: true,
	}
	result, err := runner.Forget(testContext(t), repo, opts)
	if err != nil {
		t.Fatalf("Forget(repo, opts) error = %v", err)
	}
	if result.Status != StatusCompleted || result.Operation != OperationForget || result.RunID != opts.RunID {
		t.Fatalf("Forget result = %+v", result)
	}

	// The alternative Forget(ForgetOptions{Repo: ...}) form must work too.
	opts.Repo = repo
	opts.RunID = "run-forget-options"
	result, err = runner.Forget(testContext(t), opts)
	if err != nil {
		t.Fatalf("Forget(opts) error = %v", err)
	}
	if result.RunID != opts.RunID || result.Status != StatusCompleted {
		t.Fatalf("Forget(opts) result = %+v", result)
	}
}

func TestForgetDetectsExternalLock(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	result, err := runner.Forget(testContext(t), fakeRepo("fake://forget-locked"), ForgetOptions{
		RunID: "run-forget-lock", KeepLast: 1,
	})
	if !errors.Is(err, ErrExternalLock) {
		t.Fatalf("Forget() error = %v, want ErrExternalLock", err)
	}
	var lockErr *ExternalLockError
	if !errors.As(err, &lockErr) {
		t.Fatalf("Forget() error type = %T, want *ExternalLockError", err)
	}
	if result == nil || result.Status != StatusFailed {
		t.Fatalf("Forget() result = %+v, want failed", result)
	}
	if strings.Contains(err.Error(), fakeResticPassword) {
		t.Fatalf("Forget() error leaked password: %v", err)
	}
}

func TestRunnerSerializesWritesWithRepoLocker(t *testing.T) {
	t.Parallel()
	locker := NewRepoLocker()
	runner := NewRunner(RunnerConfig{
		ResticPath: os.Args[0],
		PrefixArgs: []string{"-test.run=TestResticHelperProcess", "--"},
		Env:        []string{fakeResticEnv + "=1"},
		Locker:     locker,
	})
	repo := fakeRepo("fake://init-ok")

	release, err := locker.Acquire(context.Background(), repo.lockKey())
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}

	blockedCtx, blockedCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer blockedCancel()
	if _, err := runner.Init(blockedCtx, repo, InitOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		release()
		t.Fatalf("Init() while locked error = %v, want context.DeadlineExceeded", err)
	}

	release()
	result, err := runner.Init(testContext(t), repo, InitOptions{})
	if err != nil {
		t.Fatalf("Init() after release error = %v", err)
	}
	if result.Status != StatusCompleted {
		t.Fatalf("Init() status = %q", result.Status)
	}
}

func TestOperationValidation(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	ctx := testContext(t)

	if _, err := runner.Backup(ctx, Repository{}, BackupOptions{Paths: []string{"/data"}}); err == nil {
		t.Fatal("Backup() with empty repository returned nil error")
	}
	if _, err := runner.Backup(ctx, fakeRepo("fake://backup-progress"), BackupOptions{}); err == nil {
		t.Fatal("Backup() without paths returned nil error")
	}
	if _, err := runner.Restore(ctx, fakeRepo("fake://restore-ok"), RestoreOptions{Target: "/restore"}); err == nil {
		t.Fatal("Restore() without snapshot returned nil error")
	}
	if _, err := runner.Restore(ctx, fakeRepo("fake://restore-ok"), RestoreOptions{SnapshotID: "snap-1"}); err == nil {
		t.Fatal("Restore() without target returned nil error")
	}
}

func TestKeyPasswdInvokesResticStdinAndSanitizesBothPasswords(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	ctx := testContext(t)
	result, err := runner.KeyPasswd(ctx, fakeRepo("fake://key-passwd-ok"), KeyPasswdOptions{NewPassword: "new-fake-secret"})
	if err != nil {
		t.Fatalf("KeyPasswd() error = %v", err)
	}
	if result.Operation != OperationKeyPasswd || result.Status != StatusCompleted {
		t.Fatalf("KeyPasswd result = %+v", result)
	}
	if strings.Contains(result.Output, fakeResticPassword) || strings.Contains(result.Output, "new-fake-secret") {
		t.Fatalf("KeyPasswd output leaked secrets: %q", result.Output)
	}
	if !strings.Contains(result.Output, "***") {
		t.Fatalf("KeyPasswd output missing redaction marker: %q", result.Output)
	}

	failed, err := runner.KeyPasswd(ctx, fakeRepo("fake://key-passwd-fail"), KeyPasswdOptions{NewPassword: "new-fake-secret"})
	if err == nil {
		t.Fatal("KeyPasswd(fail) returned nil error")
	}
	if failed == nil || failed.Status != StatusFailed {
		t.Fatalf("KeyPasswd(fail) result = %+v", failed)
	}
	if strings.Contains(err.Error(), fakeResticPassword) || strings.Contains(err.Error(), "new-fake-secret") {
		t.Fatalf("KeyPasswd(fail) error leaked secrets: %v", err)
	}
	if strings.Contains(failed.Output, fakeResticPassword) || strings.Contains(failed.Output, "new-fake-secret") {
		t.Fatalf("KeyPasswd(fail) output leaked secrets: %q", failed.Output)
	}
}

func TestSnapshotsRejectsEmptyStdoutAsParseFailure(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	result, err := runner.Snapshots(testContext(t), fakeRepo("fake://snapshots-empty"), SnapshotsOptions{})
	if err == nil {
		t.Fatal("Snapshots(empty stdout) returned nil error")
	}
	if result == nil || result.Status != StatusFailed {
		t.Fatalf("Snapshots(empty stdout) result = %+v, want failed", result)
	}
}

func TestRESTPasswordIsRedactedFromOutputWarningsErrorsAndEvents(t *testing.T) {
	t.Parallel()
	runner := newFakeRunner(t)
	ctx := testContext(t)
	sub := runner.EventBus().SubscribeBuffer(ctx, 128)
	defer sub.Close()

	repo := Repository{
		Location: "fake://backup-rest-secret-leak",
		Password: fakeResticPassword,
		Env: []string{
			"RESTIC_REST_USERNAME=rest-user",
			"RESTIC_REST_PASSWORD=" + fakeResticRESTPassword,
		},
	}
	result, err := runner.Backup(ctx, repo, BackupOptions{RunID: "run-rest-leak", Paths: []string{"/data"}})
	if err == nil {
		t.Fatal("Backup() error = nil, want failure")
	}
	secrets := []string{fakeResticPassword, fakeResticRESTPassword}
	check := func(label, text string) {
		t.Helper()
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Fatalf("%s leaked secret %q: %s", label, secret, text)
			}
		}
	}
	check("error", err.Error())
	if result == nil {
		t.Fatal("Backup() result = nil")
	}
	check("result output", result.Output)
	check("result progress", fmt.Sprintf("%+v", result.Progress))
	check("result warnings", fmt.Sprintf("%+v", result.Warnings))
	check("result error message", err.Error())
	if !strings.Contains(result.Output, "***") {
		t.Fatalf("result output was not redacted: %q", result.Output)
	}
	if len(result.Warnings) == 0 {
		t.Fatal("expected sanitized warnings")
	}
	for _, warning := range result.Warnings {
		check("warning", warning.Message+warning.During+warning.Item)
	}

	saw := map[EventType]bool{}
	for {
		select {
		case ev := <-sub.Events():
			saw[ev.Type] = true
			raw, marshalErr := json.Marshal(ev)
			if marshalErr != nil {
				t.Fatalf("json.Marshal(event) error = %v", marshalErr)
			}
			check("event "+string(ev.Type), string(raw))
		default:
			goto drained
		}
	}
drained:
	for _, want := range []EventType{EventRunStarted, EventRunProgress, EventRunWarning, EventRunSummary, EventRunFailed} {
		if !saw[want] {
			t.Fatalf("missing event %q; saw %v", want, saw)
		}
	}
}

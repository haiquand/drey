package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	fakeV014Env          = "DREY_TEST_FAKE_RESTIC_V014"
	fakeV014DestPass     = "v014-dest-repo-s3cr3t-pass"
	fakeV014SrcPass      = "v014-src-repo-s3cr3t-pass"
	fakeV014DestRESTPass = "v014-dest-rest-s3cr3t-pass"
	fakeV014SrcRESTPass  = "v014-src-rest-s3cr3t-pass"
	fakeV014URLPass      = "v014-url-embedded-s3cr3t-pass"
)

func TestResticV014HelperProcess(t *testing.T) {
	if os.Getenv(fakeV014Env) != "1" {
		return
	}
	sep := -1
	for i, arg := range os.Args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep < 0 {
		return
	}
	os.Exit(fakeV014Main(os.Args[sep+1:]))
}

func fakeV014Main(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "missing op")
		return 2
	}
	for _, secret := range []string{fakeV014DestPass, fakeV014SrcPass, fakeV014DestRESTPass, fakeV014SrcRESTPass, fakeV014URLPass} {
		for _, arg := range args {
			if strings.Contains(arg, secret) {
				fmt.Fprintf(os.Stderr, "LEAK: secret found in argv: %s\n", arg)
				return 99
			}
		}
	}
	repo := os.Getenv("RESTIC_REPOSITORY")
	op := args[0]

	switch repo {
	case "fake://v014-backup-args":
		if op != "backup" {
			return 44
		}
		summary := map[string]any{
			"message_type": "summary",
			"snapshot_id":  "snap-v014-args",
			"files_new":    1,
		}
		b, _ := json.Marshal(summary)
		fmt.Println(string(b))
		return 0
	case "fake://v014-backup-skip-unchanged":
		if op != "backup" {
			return 44
		}
		if !slices.Contains(args, "--skip-if-unchanged") {
			fmt.Fprintln(os.Stderr, "missing --skip-if-unchanged")
			return 44
		}
		fmt.Println(`{"message_type":"summary","files_new":0,"files_changed":0,"files_unmodified":5,"snapshot_id":""}`)
		return 0
	case "fake://v014-backup-exit3-empty-snap":
		if op != "backup" {
			return 44
		}
		fmt.Println(`{"message_type":"summary","files_new":0,"snapshot_id":""}`)
		fmt.Fprintln(os.Stderr, "warning: unreadable file")
		return 3
	case "fake://v014-init-chunker":
		if op != "init" {
			return 44
		}
		if !slices.Contains(args, "--copy-chunker-params") || !slices.Contains(args, "--from-repo") {
			fmt.Fprintln(os.Stderr, "missing chunker flags")
			return 44
		}
		if os.Getenv("RESTIC_PASSWORD") != fakeV014DestPass ||
			os.Getenv("RESTIC_FROM_PASSWORD") != fakeV014SrcPass ||
			os.Getenv("RESTIC_FROM_REST_USERNAME") != "src-user" ||
			os.Getenv("RESTIC_FROM_REST_PASSWORD") != fakeV014SrcRESTPass {
			fmt.Fprintln(os.Stderr, "missing expected RESTIC_FROM_* / RESTIC_PASSWORD env")
			return 45
		}
		fmt.Fprintf(os.Stdout, `{"message_type":"initialized","id":"repo-chunker-id","note":"%s %s %s"}`+"\n",
			fakeV014DestPass, fakeV014SrcPass, fakeV014SrcRESTPass)
		return 0
	case "fake://v014-copy-ok":
		if op != "copy" {
			return 44
		}
		if os.Getenv("RESTIC_PASSWORD") != fakeV014DestPass ||
			os.Getenv("RESTIC_FROM_PASSWORD") != fakeV014SrcPass ||
			os.Getenv("RESTIC_REST_USERNAME") != "dest-user" ||
			os.Getenv("RESTIC_REST_PASSWORD") != fakeV014DestRESTPass ||
			os.Getenv("RESTIC_FROM_REST_USERNAME") != "src-user" ||
			os.Getenv("RESTIC_FROM_REST_PASSWORD") != fakeV014SrcRESTPass {
			fmt.Fprintln(os.Stderr, "copy env mismatch")
			return 45
		}
		fmt.Println(`snapshot a1b2c3d4 copied as deadbeef01234567`)
		fmt.Println(`{"message_type":"summary","copied_snapshots":2,"snapshot_ids":["deadbeef01234567","cafebabe01234567"]}`)
		return 0
	case "fake://v014-copy-exit3":
		if op != "copy" {
			return 44
		}
		fmt.Println(`snapshot a1b2c3d4 copied to 1234567890abcdef`)
		fmt.Fprintf(os.Stderr, "warning: partial issue dest=%s src=%s src_rest=%s dest_rest=%s\n",
			fakeV014DestPass, fakeV014SrcPass, fakeV014SrcRESTPass, fakeV014DestRESTPass)
		return 3
	case "fake://v014-copy-a", "fake://v014-copy-b":
		if op != "copy" {
			return 44
		}
		time.Sleep(15 * time.Millisecond)
		fmt.Println(`{"message_type":"summary","copied_snapshots":1,"snapshot_ids":["abcd1234"]}`)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unexpected repo %s\n", repo)
		return 50
	}
}

func newV014Runner(t *testing.T, logger *slog.Logger) *Runner {
	t.Helper()
	return NewRunner(RunnerConfig{
		ResticPath: os.Args[0],
		PrefixArgs: []string{"-test.run=TestResticV014HelperProcess", "--"},
		Env:        []string{fakeV014Env + "=1"},
		Logger:     logger,
	})
}

func TestRunnerBackupV014OptionsAndDebugLogs(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	runner := newV014Runner(t, logger)

	repo := Repository{
		Location: "fake://v014-backup-args",
		Password: fakeV014DestPass,
		Env: []string{
			"RESTIC_REST_USERNAME=dest-user",
			"RESTIC_REST_PASSWORD=" + fakeV014DestRESTPass,
		},
	}

	// Invalid option fails before exec.
	if _, err := runner.Backup(testContext(t), repo, BackupOptions{
		Paths:       []string{"/data"},
		Compression: "bogus",
	}); err == nil {
		t.Fatal("expected error for invalid compression")
	}

	res, err := runner.Backup(testContext(t), repo, BackupOptions{
		RunID:             "run-v014-args",
		Paths:             []string{"/photos"},
		Tags:              []string{"media"},
		Excludes:          []string{"*.tmp"},
		IExcludes:         []string{"*.jpg"},
		ExcludeFiles:      []string{"/etc/exclude"},
		ExcludeCaches:     true,
		ExcludeIfPresent:  []string{".nobackup"},
		ExcludeLargerThan: "100M",
		OneFileSystem:     true,
		Host:              "nas-home",
		Compression:       "max",
		SkipIfUnchanged:   true,
		LimitUpload:       512,
		LimitDownload:     1024,
		ReadConcurrency:   4,
	})
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	if res.Status != StatusCompleted || res.SkippedNoChanges {
		t.Fatalf("unexpected Backup result: %+v", res)
	}

	all := logs.String()
	for _, secret := range []string{fakeV014DestPass, fakeV014DestRESTPass} {
		if strings.Contains(all, secret) {
			t.Fatalf("DEBUG logs leaked %q:\n%s", secret, all)
		}
	}
	var startArgs []string
	for _, line := range strings.Split(strings.TrimSpace(all), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] == "exec.start" {
			for _, a := range entry["args"].([]any) {
				startArgs = append(startArgs, a.(string))
			}
		}
	}
	for _, want := range []string{
		"--host", "nas-home",
		"--compression", "max",
		"--skip-if-unchanged",
		"--iexclude", "*.jpg",
		"--exclude-file", "/etc/exclude",
		"--exclude-caches",
		"--exclude-if-present", ".nobackup",
		"--exclude-larger-than", "100M",
		"--one-file-system",
		"--limit-upload", "512",
		"--limit-download", "1024",
		"--read-concurrency", "4",
	} {
		if !slices.Contains(startArgs, want) {
			t.Fatalf("exec.start args missing %q: %v", want, startArgs)
		}
	}
}

func TestRunnerBackupSkipIfUnchangedAndExit3(t *testing.T) {
	t.Parallel()
	runner := newV014Runner(t, nil)

	// exit 0 + empty summary snapshot_id => SkippedNoChanges = true, StatusCompleted.
	res, err := runner.Backup(testContext(t), Repository{
		Location: "fake://v014-backup-skip-unchanged",
		Password: fakeV014DestPass,
	}, BackupOptions{
		Paths:           []string{"/data"},
		SkipIfUnchanged: true,
	})
	if err != nil {
		t.Fatalf("Backup(skip unchanged) error = %v", err)
	}
	if res.Status != StatusCompleted || !res.SkippedNoChanges || res.SnapshotID != "" {
		t.Fatalf("Backup(skip unchanged) = %+v, want completed + SkippedNoChanges=true", res)
	}

	// dry-run with empty snapshot_id must NOT be marked SkippedNoChanges.
	dry, err := runner.Backup(testContext(t), Repository{
		Location: "fake://v014-backup-skip-unchanged",
		Password: fakeV014DestPass,
	}, BackupOptions{
		Paths:           []string{"/data"},
		SkipIfUnchanged: true,
		DryRun:          true,
	})
	if err != nil {
		t.Fatalf("Backup(dry-run) error = %v", err)
	}
	if dry.SkippedNoChanges {
		t.Fatalf("dry-run must not set SkippedNoChanges: %+v", dry)
	}

	// exit 3 + empty snapshot_id => StatusCompletedWithWarnings, SkippedNoChanges = false.
	warn, err := runner.Backup(testContext(t), Repository{
		Location: "fake://v014-backup-exit3-empty-snap",
		Password: fakeV014DestPass,
	}, BackupOptions{
		Paths:           []string{"/data"},
		SkipIfUnchanged: true,
	})
	if err != nil {
		t.Fatalf("Backup(exit3) error = %v", err)
	}
	if warn.Status != StatusCompletedWithWarnings || warn.ExitCode != 3 || warn.SkippedNoChanges {
		t.Fatalf("Backup(exit3) = %+v, want completed_with_warnings + SkippedNoChanges=false", warn)
	}
}

func TestRunnerInitCopyChunkerParamsAndDebugLogs(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	runner := newV014Runner(t, logger)

	dest := Repository{
		Location: "fake://v014-init-chunker",
		Password: fakeV014DestPass,
	}
	src := Repository{
		Location: "https://src-user:" + fakeV014URLPass + "@src.example.com/restic",
		Password: fakeV014SrcPass,
		Env: []string{
			"RESTIC_REST_USERNAME=src-user",
			"RESTIC_REST_PASSWORD=" + fakeV014SrcRESTPass,
		},
	}

	res, err := runner.Init(testContext(t), dest, InitOptions{
		RunID:                 "run-init-chunker",
		CopyChunkerParamsFrom: &src,
	})
	if err != nil {
		t.Fatalf("Init(copy-chunker-params) error = %v", err)
	}
	if res.Status != StatusCompleted || res.RepositoryID != "repo-chunker-id" {
		t.Fatalf("Init() = %+v", res)
	}

	for _, secret := range []string{fakeV014DestPass, fakeV014SrcPass, fakeV014SrcRESTPass, fakeV014URLPass} {
		if strings.Contains(res.Output, secret) {
			t.Fatalf("Init output leaked %q: %s", secret, res.Output)
		}
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("Init DEBUG logs leaked %q: %s", secret, logs.String())
		}
	}
	all := logs.String()
	for _, want := range []string{"--from-repo", "https://src.example.com/restic", "--copy-chunker-params"} {
		if !strings.Contains(all, want) {
			t.Fatalf("Init DEBUG logs missing %q:\n%s", want, all)
		}
	}
}

func TestRunnerCopyFiltersExit3RedactionAndConcurrency(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	runner := newV014Runner(t, logger)

	from := Repository{
		Location: "https://src-user:" + fakeV014URLPass + "@src.example.com/repo",
		Password: fakeV014SrcPass,
		Env: []string{
			"RESTIC_REST_USERNAME=src-user",
			"RESTIC_REST_PASSWORD=" + fakeV014SrcRESTPass,
		},
	}
	to := Repository{
		Location: "fake://v014-copy-ok",
		Password: fakeV014DestPass,
		Env: []string{
			"RESTIC_REST_USERNAME=dest-user",
			"RESTIC_REST_PASSWORD=" + fakeV014DestRESTPass,
		},
	}

	// Self-copy rejected.
	if _, err := runner.Copy(testContext(t), CopyOptions{From: to, To: to}); err == nil {
		t.Fatal("expected self-copy error")
	}

	res, err := runner.Copy(testContext(t), CopyOptions{
		RunID:       "run-copy-ok",
		From:        from,
		To:          to,
		Hosts:       []string{"nas-01"},
		Tags:        []string{"nightly"},
		Paths:       []string{"/data"},
		SnapshotIDs: []string{"a1b2c3d4"},
	})
	if err != nil {
		t.Fatalf("Copy() error = %v", err)
	}
	if res.Operation != OperationCopy || res.Status != StatusCompleted {
		t.Fatalf("Copy() = %+v", res)
	}
	if res.Summary == nil || res.Summary.CopiedSnapshots != 2 || len(res.Summary.SnapshotIDs) != 2 {
		t.Fatalf("Copy() summary = %+v, want 2 snapshots", res.Summary)
	}

	all := logs.String()
	for _, secret := range []string{fakeV014DestPass, fakeV014SrcPass, fakeV014DestRESTPass, fakeV014SrcRESTPass, fakeV014URLPass} {
		if strings.Contains(all, secret) {
			t.Fatalf("Copy DEBUG logs leaked %q:\n%s", secret, all)
		}
	}
	for _, want := range []string{"copy", "--from-repo", "https://src.example.com/repo", "--host", "nas-01", "--tag", "nightly", "--path", "/data", "a1b2c3d4"} {
		if !strings.Contains(all, want) {
			t.Fatalf("Copy DEBUG logs missing %q:\n%s", want, all)
		}
	}

	// Exit code 3 is handled explicitly as completed_with_warnings and redacts all secrets.
	sub := runner.EventBus().SubscribeBuffer(testContext(t), 32)
	defer sub.Close()
	warnTo := Repository{
		Location: "fake://v014-copy-exit3",
		Password: fakeV014DestPass,
		Env: []string{
			"RESTIC_REST_USERNAME=dest-user",
			"RESTIC_REST_PASSWORD=" + fakeV014DestRESTPass,
		},
	}
	warnRes, err := runner.Copy(testContext(t), CopyOptions{From: from, To: warnTo})
	if err != nil {
		t.Fatalf("Copy(exit3) error = %v", err)
	}
	if warnRes.Status != StatusCompletedWithWarnings || warnRes.ExitCode != 3 {
		t.Fatalf("Copy(exit3) = %+v, want completed_with_warnings", warnRes)
	}
	if warnRes.Summary == nil || warnRes.Summary.CopiedSnapshots != 1 || warnRes.Summary.SnapshotIDs[0] != "1234567890abcdef" {
		t.Fatalf("Copy(exit3) summary = %+v", warnRes.Summary)
	}
	for _, secret := range []string{fakeV014DestPass, fakeV014SrcPass, fakeV014DestRESTPass, fakeV014SrcRESTPass, fakeV014URLPass} {
		if strings.Contains(warnRes.Output, secret) {
			t.Fatalf("Copy(exit3) output leaked %q: %s", secret, warnRes.Output)
		}
	}

	// Concurrent opposite copies (A->B and B->A) must complete without deadlock.
	// Note: under -race each subprocess exec takes ~0.4-0.6s, so keep the
	// iteration count modest with generous timeout.
	repoA := Repository{Location: "fake://v014-copy-a", Password: fakeV014SrcPass}
	repoB := Repository{Location: "fake://v014-copy-b", Password: fakeV014DestPass}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := runner.Copy(ctx, CopyOptions{From: repoA, To: repoB}); err != nil {
				t.Errorf("Copy(A->B) error = %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := runner.Copy(ctx, CopyOptions{From: repoB, To: repoA}); err != nil {
				t.Errorf("Copy(B->A) error = %v", err)
			}
		}()
	}
	wg.Wait()
}

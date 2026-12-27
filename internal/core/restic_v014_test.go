package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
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
		if !slices.Contains(args, "--copy-chunker-params") {
			fmt.Fprintln(os.Stderr, "missing --copy-chunker-params flag")
			return 44
		}
		if slices.Contains(args, "--from-repo") {
			fmt.Fprintf(os.Stderr, "unexpected --from-repo in argv: %v\n", args)
			return 46
		}
		if _, ok := os.LookupEnv("RESTIC_FROM_REST_USERNAME"); ok {
			fmt.Fprintln(os.Stderr, "unexpected RESTIC_FROM_REST_USERNAME env")
			return 45
		}
		if _, ok := os.LookupEnv("RESTIC_FROM_REST_PASSWORD"); ok {
			fmt.Fprintln(os.Stderr, "unexpected RESTIC_FROM_REST_PASSWORD env")
			return 45
		}
		wantFrom := "rest:https://src-user:" + fakeV014URLPass + "@src.example.com/restic"
		if os.Getenv("RESTIC_PASSWORD") != fakeV014DestPass ||
			os.Getenv("RESTIC_FROM_PASSWORD") != fakeV014SrcPass ||
			os.Getenv("RESTIC_FROM_REPOSITORY") != wantFrom {
			fmt.Fprintln(os.Stderr, "missing expected RESTIC_FROM_REPOSITORY / RESTIC_FROM_PASSWORD / RESTIC_PASSWORD env")
			return 45
		}
		fmt.Fprintf(os.Stdout, `{"message_type":"initialized","id":"repo-chunker-id","note":"%s %s %s"}`+"\n",
			fakeV014DestPass, fakeV014SrcPass, fakeV014URLPass)
		return 0
	case "fake://v014-copy-ok":
		if op != "copy" {
			return 44
		}
		if slices.Contains(args, "--from-repo") {
			fmt.Fprintf(os.Stderr, "unexpected --from-repo in argv: %v\n", args)
			return 46
		}
		if _, ok := os.LookupEnv("RESTIC_FROM_REST_USERNAME"); ok {
			fmt.Fprintln(os.Stderr, "unexpected RESTIC_FROM_REST_USERNAME env")
			return 45
		}
		if _, ok := os.LookupEnv("RESTIC_FROM_REST_PASSWORD"); ok {
			fmt.Fprintln(os.Stderr, "unexpected RESTIC_FROM_REST_PASSWORD env")
			return 45
		}
		wantFrom := "rest:https://src-user:" + fakeV014URLPass + "@src.example.com/repo"
		if os.Getenv("RESTIC_PASSWORD") != fakeV014DestPass ||
			os.Getenv("RESTIC_FROM_PASSWORD") != fakeV014SrcPass ||
			os.Getenv("RESTIC_REST_USERNAME") != "dest-user" ||
			os.Getenv("RESTIC_REST_PASSWORD") != fakeV014DestRESTPass ||
			os.Getenv("RESTIC_FROM_REPOSITORY") != wantFrom {
			fmt.Fprintln(os.Stderr, "copy env mismatch")
			return 45
		}
		// Match real restic 0.18.1 `copy --json` plain-text stdout format.
		fmt.Println(`
snapshot 767f74c5 of [/src_data] at 2026-12-27 01:22:04.047591835 +0800 CST by dhq@sandbox
  copy started, this may take a while...
[0:00] 100.00%  2 / 2 packs copied

snapshot 3e4162a0 saved

snapshot eecd284c of [/src_data] at 2026-12-27 01:22:04.752008359 +0800 CST by dhq@sandbox
  copy started, this may take a while...
[0:00] 100.00%  2 / 2 packs copied

snapshot 5a340ff7 saved`)
		return 0
	case "fake://v014-copy-exit3":
		if op != "copy" {
			return 44
		}
		fmt.Println(`snapshot 1234567890abcdef saved`)
		fmt.Fprintf(os.Stderr, "warning: partial issue dest=%s src=%s src_rest=%s dest_rest=%s\n",
			fakeV014DestPass, fakeV014SrcPass, fakeV014URLPass, fakeV014DestRESTPass)
		return 3
	case "rest:https://dest.example.com/target":
		if op != "copy" {
			return 44
		}
		if slices.Contains(args, "--from-repo") {
			fmt.Fprintf(os.Stderr, "unexpected --from-repo in argv: %v\n", args)
			return 46
		}
		if _, ok := os.LookupEnv("RESTIC_FROM_REST_USERNAME"); ok {
			fmt.Fprintln(os.Stderr, "unexpected RESTIC_FROM_REST_USERNAME env")
			return 45
		}
		if _, ok := os.LookupEnv("RESTIC_FROM_REST_PASSWORD"); ok {
			fmt.Fprintln(os.Stderr, "unexpected RESTIC_FROM_REST_PASSWORD env")
			return 45
		}
		wantFrom := "rest:https://src-user:" + fakeV014URLPass + "@src.example.com/repo"
		if os.Getenv("RESTIC_REPOSITORY") != "rest:https://dest.example.com/target" ||
			os.Getenv("RESTIC_REST_USERNAME") != "dest-user" ||
			os.Getenv("RESTIC_REST_PASSWORD") != fakeV014DestRESTPass ||
			os.Getenv("RESTIC_FROM_REPOSITORY") != wantFrom ||
			os.Getenv("RESTIC_FROM_PASSWORD") != fakeV014SrcPass {
			fmt.Fprintln(os.Stderr, "target rest: env mismatch")
			return 45
		}
		fmt.Println(`snapshot deadbeef saved`)
		return 0
	case "fake://v014-copy-a", "fake://v014-copy-b":
		if op != "copy" {
			return 44
		}
		time.Sleep(15 * time.Millisecond)
		fmt.Println(`snapshot abcd1234 saved`)
		return 0
	case "rest:https://echo.example.com/repo":
		restPass := os.Getenv("RESTIC_REST_PASSWORD")
		fromRepo := os.Getenv("RESTIC_FROM_REPOSITORY")
		fromPass := os.Getenv("RESTIC_FROM_PASSWORD")
		if op == "backup" {
			fmt.Printf(`{"message_type":"error","error":{"message":"echo dest=%s"}}`+"\n", restPass)
			fmt.Fprintf(os.Stderr, "backup stderr dest=%s\n", restPass)
			return 1
		}
		if op == "init" {
			fmt.Printf("init stdout dest=%s from_repo=%s from_pass=%s\n", restPass, fromRepo, fromPass)
			fmt.Fprintf(os.Stderr, "init stderr dest=%s from_repo=%s from_pass=%s\n", restPass, fromRepo, fromPass)
			return 1
		}
		if op == "copy" {
			fmt.Printf("copy stdout dest=%s from_repo=%s from_pass=%s\n", restPass, fromRepo, fromPass)
			fmt.Fprintf(os.Stderr, "copy stderr dest=%s from_repo=%s from_pass=%s\n", restPass, fromRepo, fromPass)
			return 1
		}
		return 44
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
	// Use Drey's canonical rest:https://user:pass@host/path format WITHOUT
	// explicit RESTIC_REST_* env to verify credentials are omitted from argv
	// and injected via RESTIC_FROM_REPOSITORY and RESTIC_FROM_PASSWORD.
	src := Repository{
		Location: "rest:https://src-user:" + fakeV014URLPass + "@src.example.com/restic",
		Password: fakeV014SrcPass,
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

	for _, secret := range []string{fakeV014DestPass, fakeV014SrcPass, fakeV014URLPass, "src-user", "src.example.com"} {
		if strings.Contains(res.Output, secret) {
			t.Fatalf("Init output leaked %q: %s", secret, res.Output)
		}
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("Init DEBUG logs leaked %q: %s", secret, logs.String())
		}
	}
	all := logs.String()
	if strings.Contains(all, "--from-repo") {
		t.Fatalf("Init DEBUG logs unexpectedly contained --from-repo:\n%s", all)
	}
	if !strings.Contains(all, "--copy-chunker-params") {
		t.Fatalf("Init DEBUG logs missing --copy-chunker-params:\n%s", all)
	}
}

func TestRunnerCopyFiltersExit3RedactionAndConcurrency(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	runner := newV014Runner(t, logger)

	from := Repository{
		Location: "rest:https://src-user:" + fakeV014URLPass + "@src.example.com/repo",
		Password: fakeV014SrcPass,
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
	if res.Summary == nil || res.Summary.CopiedSnapshots != 2 || !slices.Equal(res.Summary.SnapshotIDs, []string{"3e4162a0", "5a340ff7"}) {
		t.Fatalf("Copy() summary = %+v, want 2 snapshots [3e4162a0 5a340ff7]", res.Summary)
	}

	all := logs.String()
	for _, secret := range []string{fakeV014DestPass, fakeV014SrcPass, fakeV014DestRESTPass, fakeV014URLPass, "src-user", "src.example.com"} {
		if strings.Contains(all, secret) {
			t.Fatalf("Copy DEBUG logs leaked %q:\n%s", secret, all)
		}
	}
	if strings.Contains(all, "--from-repo") {
		t.Fatalf("Copy DEBUG logs unexpectedly contained --from-repo:\n%s", all)
	}
	for _, want := range []string{"copy", "--host", "nas-01", "--tag", "nightly", "--path", "/data", "a1b2c3d4"} {
		if !strings.Contains(all, want) {
			t.Fatalf("Copy DEBUG logs missing %q:\n%s", want, all)
		}
	}

	// Target repository using rest:https://user:pass@host also strips userinfo
	// and injects RESTIC_REST_USERNAME / RESTIC_REST_PASSWORD.
	restTarget := Repository{
		Location: "rest:https://dest-user:" + fakeV014DestRESTPass + "@dest.example.com/target",
		Password: fakeV014DestPass,
	}
	targetRes, err := runner.Copy(testContext(t), CopyOptions{From: from, To: restTarget})
	if err != nil {
		t.Fatalf("Copy(rest: target) error = %v", err)
	}
	if targetRes.Summary == nil || targetRes.Summary.CopiedSnapshots != 1 || targetRes.Summary.SnapshotIDs[0] != "deadbeef" {
		t.Fatalf("Copy(rest: target) summary = %+v", targetRes.Summary)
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
	for _, secret := range []string{fakeV014DestPass, fakeV014SrcPass, fakeV014DestRESTPass, fakeV014URLPass} {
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

func TestParseCopySummaryRealRestic0181Fixtures(t *testing.T) {
	t.Parallel()
	const firstCopy = `
snapshot 767f74c5 of [/tmp/tmp.n6ijThBuju/src_data] at 2026-12-27 01:22:04.047591835 +0800 CST by dhq@sandbox
  copy started, this may take a while...
[0:00] 100.00%  2 / 2 packs copied

snapshot 3e4162a0 saved
snapshot 3e4162a0 saved

snapshot eecd284c of [/tmp/tmp.n6ijThBuju/src_data] at 2026-12-27 01:22:04.752008359 +0800 CST by dhq@sandbox
  copy started, this may take a while...
[0:00] 50.00%  1 / 2 packs copied` + "\r" + `[0:00] 100.00%  2 / 2 packs copied

snapshot 5a340ff7 saved
snapshot 1111aaaa skipped: already exists in target repository
snapshot 2222bbbb cached
old snapshot 3333cccc saved as a new snapshot 4444dddd
`
	got := parseCopySummary(firstCopy)
	wantIDs := []string{"3e4162a0", "5a340ff7", "4444dddd"}
	if got.CopiedSnapshots != 3 || !slices.Equal(got.SnapshotIDs, wantIDs) {
		t.Fatalf("parseCopySummary(real 0.18.1) = %+v, want count=3 ids=%v", got, wantIDs)
	}

	// Second copy when everything already exists in target emits empty stdout.
	empty := parseCopySummary("")
	if empty.CopiedSnapshots != 0 || len(empty.SnapshotIDs) != 0 {
		t.Fatalf("parseCopySummary(empty) = %+v, want 0 snapshots", empty)
	}
}

func TestResticCopyAndSkipIfUnchangedIntegration(t *testing.T) {
	resticBin, err := exec.LookPath("restic")
	if err != nil {
		t.Skip("restic not installed")
	}
	srcDir := t.TempDir()
	srcRepoDir := filepath.Join(t.TempDir(), "src-repo")
	dstRepoDir := filepath.Join(t.TempDir(), "dst-repo")
	if err := os.WriteFile(filepath.Join(srcDir, "one.txt"), []byte("hello one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Back up "." from inside srcDir so unrelated parent directory mtime churn
	// (e.g. /tmp updates by other tests) never causes spurious dirs_changed.
	t.Chdir(srcDir)

	runner := NewRunner(RunnerConfig{ResticPath: resticBin})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	srcRepo := Repository{Location: srcRepoDir, Password: "src-int-password-1"}
	dstRepo := Repository{Location: dstRepoDir, Password: "dst-int-password-2"}

	if _, err := runner.Init(ctx, srcRepo, InitOptions{}); err != nil {
		t.Fatalf("Init(src) error = %v", err)
	}
	if _, err := runner.Init(ctx, dstRepo, InitOptions{CopyChunkerParamsFrom: &srcRepo}); err != nil {
		t.Fatalf("Init(dst --copy-chunker-params) error = %v", err)
	}

	// First backup creates snapshot 1.
	b1, err := runner.Backup(ctx, srcRepo, BackupOptions{
		Paths:           []string{"."},
		Tags:            []string{"t1"},
		Host:            "int-host",
		SkipIfUnchanged: true,
	})
	if err != nil {
		t.Fatalf("Backup(1) error = %v", err)
	}
	if b1.Status != StatusCompleted || b1.SkippedNoChanges || b1.SnapshotID == "" {
		t.Fatalf("Backup(1) = %+v, want created snapshot", b1)
	}

	// Repeat backup with no changes => SkippedNoChanges=true and StatusCompleted.
	bSkip, err := runner.Backup(ctx, srcRepo, BackupOptions{
		Paths:           []string{"."},
		Tags:            []string{"t1"},
		Host:            "int-host",
		SkipIfUnchanged: true,
	})
	if err != nil {
		t.Fatalf("Backup(skip) error = %v", err)
	}
	if bSkip.Status != StatusCompleted || !bSkip.SkippedNoChanges || bSkip.SnapshotID != "" {
		t.Fatalf("Backup(skip) = %+v, want completed + SkippedNoChanges=true", bSkip)
	}

	// Second changed backup creates snapshot 2.
	if err := os.WriteFile(filepath.Join(srcDir, "two.txt"), []byte("hello two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Backup(ctx, srcRepo, BackupOptions{
		Paths: []string{"."},
		Tags:  []string{"t2"},
		Host:  "int-host",
	}); err != nil {
		t.Fatalf("Backup(2) error = %v", err)
	}

	// First copy transfers 2 snapshots.
	c1, err := runner.Copy(ctx, CopyOptions{From: srcRepo, To: dstRepo})
	if err != nil {
		t.Fatalf("Copy(1) error = %v", err)
	}
	if c1.Status != StatusCompleted || c1.Summary == nil || c1.Summary.CopiedSnapshots != 2 || len(c1.Summary.SnapshotIDs) != 2 {
		t.Fatalf("Copy(1) = %+v, summary = %+v, want 2 snapshots", c1.CommandResult, c1.Summary)
	}
	dstSnaps, err := runner.Snapshots(ctx, dstRepo, SnapshotsOptions{})
	if err != nil {
		t.Fatalf("Snapshots(dst) error = %v", err)
	}
	if len(dstSnaps.Snapshots) != 2 {
		t.Fatalf("dst snapshot count = %d, want 2", len(dstSnaps.Snapshots))
	}

	// Second copy skips all snapshots => 0 copied.
	c2, err := runner.Copy(ctx, CopyOptions{From: srcRepo, To: dstRepo})
	if err != nil {
		t.Fatalf("Copy(2) error = %v", err)
	}
	if c2.Status != StatusCompleted || c2.Summary == nil || c2.Summary.CopiedSnapshots != 0 || len(c2.Summary.SnapshotIDs) != 0 {
		t.Fatalf("Copy(2) = %+v, summary = %+v, want 0 snapshots", c2.CommandResult, c2.Summary)
	}

	// Third backup + incremental copy => 1 copied.
	if err := os.WriteFile(filepath.Join(srcDir, "three.txt"), []byte("hello three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Backup(ctx, srcRepo, BackupOptions{
		Paths:             []string{"."},
		Tags:              []string{"t3"},
		Host:              "int-host",
		ExcludeLargerThan: "1M",
	}); err != nil {
		t.Fatalf("Backup(3) with ExcludeLargerThan=1M error = %v", err)
	}
	// Invalid IEC suffix must be rejected before invoking restic.
	if _, err := runner.Backup(ctx, srcRepo, BackupOptions{
		Paths:             []string{"."},
		Tags:              []string{"t-invalid-size"},
		Host:              "int-host",
		ExcludeLargerThan: "10MiB",
	}); err == nil {
		t.Fatalf("Backup(10MiB) = nil, want validation error")
	}
	c3, err := runner.Copy(ctx, CopyOptions{From: srcRepo, To: dstRepo})
	if err != nil {
		t.Fatalf("Copy(3) error = %v", err)
	}
	if c3.Status != StatusCompleted || c3.Summary == nil || c3.Summary.CopiedSnapshots != 1 || len(c3.Summary.SnapshotIDs) != 1 {
		t.Fatalf("Copy(3) = %+v, summary = %+v, want 1 snapshot", c3.CommandResult, c3.Summary)
	}
}

func TestTargetURLCredentialsRedactedAcrossBackupInitCopy(t *testing.T) {
	t.Parallel()
	const (
		destURLPass = "nb2-dest-url-secret-pass"
		srcURLPass  = "nb2-src-url-secret-pass"
	)
	runner := newV014Runner(t, nil)
	ctx := testContext(t)
	sub := runner.EventBus().SubscribeBuffer(ctx, 64)
	defer sub.Close()

	destRepo := Repository{
		Location: "rest:https://dest-user:" + destURLPass + "@echo.example.com/repo",
		Password: fakeV014DestPass,
	}
	srcRepo := Repository{
		Location: "rest:https://src-user:" + srcURLPass + "@src-echo.example.com/repo",
		Password: fakeV014SrcPass,
	}

	checkNoLeak := func(label string, cmdResult CommandResult, runErr error) {
		t.Helper()
		for _, secret := range []string{destURLPass, srcURLPass, fakeV014DestPass, fakeV014SrcPass, "src-user", srcRepo.Location} {
			if strings.Contains(cmdResult.Output, secret) {
				t.Fatalf("%s Output leaked %q: %s", label, secret, cmdResult.Output)
			}
			if runErr != nil && strings.Contains(runErr.Error(), secret) {
				t.Fatalf("%s Error leaked %q: %v", label, secret, runErr)
			}
			for _, w := range cmdResult.Warnings {
				if strings.Contains(w.Message, secret) || strings.Contains(w.Item, secret) || strings.Contains(w.During, secret) {
					t.Fatalf("%s Warning leaked %q: %+v", label, secret, w)
				}
			}
		}
		if !strings.Contains(cmdResult.Output, "***") {
			t.Fatalf("%s Output missing redaction marker: %s", label, cmdResult.Output)
		}
	}

	bRes, bErr := runner.Backup(ctx, destRepo, BackupOptions{Paths: []string{"/data"}})
	checkNoLeak("Backup", bRes.CommandResult, bErr)

	iRes, iErr := runner.Init(ctx, destRepo, InitOptions{CopyChunkerParamsFrom: &srcRepo})
	checkNoLeak("Init", iRes.CommandResult, iErr)

	cRes, cErr := runner.Copy(ctx, CopyOptions{From: srcRepo, To: destRepo})
	checkNoLeak("Copy", cRes.CommandResult, cErr)

	for {
		select {
		case ev := <-sub.Events():
			raw, _ := json.Marshal(ev)
			for _, secret := range []string{destURLPass, srcURLPass, fakeV014DestPass, fakeV014SrcPass, "src-user", srcRepo.Location} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("event %s leaked %q: %s", ev.Type, secret, raw)
				}
			}
		default:
			return
		}
	}
}

func TestWithRepoLocationCredentials(t *testing.T) {
	t.Parallel()
	if got := withRepoLocationCredentials("/srv/local/repo", "u", "p", true); got != "/srv/local/repo" {
		t.Fatalf("local path mutated: %q", got)
	}
	if got := withRepoLocationCredentials("rest:https://src.example.com/repo", "", "", false); got != "rest:https://src.example.com/repo" {
		t.Fatalf("unauth rest without preventEnvFallback mutated: %q", got)
	}
	if got := withRepoLocationCredentials("rest:https://src.example.com/repo", "", "", true); got != "rest:https://:@src.example.com/repo" {
		t.Fatalf("unauth rest with preventEnvFallback = %q, want empty userinfo :@", got)
	}
	got := withRepoLocationCredentials("rest:https://src.example.com/repo", "user@dom", "p:ss/1%", false)
	want := "rest:https://user%40dom:p%3Ass%2F1%25@src.example.com/repo"
	if got != want {
		t.Fatalf("escaped rest URL = %q, want %q", got, want)
	}
}

func TestBuildResticEnvNoDuplicates(t *testing.T) {
	t.Parallel()
	base := []string{
		"PATH=/usr/bin",
		"RESTIC_REST_USERNAME=base-user",
		"RESTIC_REST_PASSWORD=base-pass",
		"RESTIC_PASSWORD=base-repo-pass",
		"RESTIC_REPOSITORY=base-repo",
		"RESTIC_FROM_REPOSITORY=base-from-repo",
		"RESTIC_FROM_PASSWORD=base-from-pass",
	}
	extras := []string{
		"RESTIC_REST_USERNAME=extra-user",
		"RESTIC_REST_PASSWORD=extra-pass",
		"RESTIC_FROM_REPOSITORY=extra-from-repo",
		"RESTIC_FROM_PASSWORD=extra-from-pass",
		"CUSTOM=one",
		"CUSTOM=two",
	}
	forced := []string{
		"RESTIC_REST_USERNAME=forced-user",
		"RESTIC_REST_PASSWORD=forced-pass",
		"RESTIC_FROM_REPOSITORY=rest:https://src-u:src-p@src.example.com/repo",
		"RESTIC_FROM_REPOSITORY=rest:https://src-u:src-p-final@src.example.com/repo",
		"RESTIC_FROM_PASSWORD=forced-from-pass-final",
	}
	env := buildResticEnv(base, extras, Repository{
		Location: "rest:https://example.com/repo",
		Password: "repo-final-pass",
	}, forced)

	seen := map[string]string{}
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if prev, dup := seen[k]; dup {
			t.Fatalf("duplicate env key %q: %q and %q", k, prev, v)
		}
		seen[k] = v
	}
	if seen["RESTIC_REST_USERNAME"] != "forced-user" ||
		seen["RESTIC_REST_PASSWORD"] != "forced-pass" ||
		seen["RESTIC_FROM_REPOSITORY"] != "rest:https://src-u:src-p-final@src.example.com/repo" ||
		seen["RESTIC_FROM_PASSWORD"] != "forced-from-pass-final" ||
		seen["RESTIC_REPOSITORY"] != "rest:https://example.com/repo" ||
		seen["RESTIC_PASSWORD"] != "repo-final-pass" ||
		seen["CUSTOM"] != "two" {
		t.Fatalf("unexpected merged env values: %+v", seen)
	}
}

package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// TestConcurrentReadsAndWrites exercises the WAL + busy_timeout configuration:
// several goroutines write while others read, and no operation may fail with a
// database lock error (the writer waits instead of returning SQLITE_BUSY).
func TestConcurrentReadsAndWrites(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "concurrent")

	seedTokens := make([]string, 0, 2)
	for i := 0; i < 2; i++ {
		_, plaintext, err := s.CreateRepoToken(ctx, repository.ID, fmt.Sprintf("seed-token-%d", i), false)
		if err != nil {
			t.Fatalf("CreateRepoToken(seed) error = %v", err)
		}
		seedTokens = append(seedTokens, plaintext)
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	record := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, err)
	}

	const (
		writerCount = 4
		readerCount = 3
		iterations  = 10
	)

	// Each writer also owns a repository of its own so the update paths can be
	// exercised without logical name conflicts; the contention being tested is
	// on the SQLite write lock, not on unique constraints.
	for w := 0; w < writerCount; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			ownRepo, err := s.CreateRepository(ctx, CreateRepositoryParams{
				Name:     fmt.Sprintf("concurrent-repo-%d", w),
				Type:     RepoTypeLocal,
				Location: fmt.Sprintf("/srv/restic/concurrent-%d", w),
				Origin:   RepoOriginInit,
				Password: []byte("writer-password"),
			})
			if err != nil {
				record(err)
				return
			}

			for i := 0; i < iterations; i++ {
				backup, err := s.CreateBackup(ctx, CreateBackupParams{
					Name:    fmt.Sprintf("concurrent-backup-%d-%d", w, i),
					RepoID:  repository.ID,
					Sources: []string{"/data"},
				})
				if err != nil {
					record(err)
					continue
				}

				// Read-then-write transactions: UpdateBackup and UpdateRepository
				// upgrade a read snapshot to a write lock. With a deferred BEGIN
				// these are the statements that failed with SQLITE_BUSY_SNAPSHOT
				// under concurrent writers.
				renamed := backup.Name + "-renamed"
				excludes := []string{fmt.Sprintf("*.tmp%d", i)}
				if _, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{
					Name:     &renamed,
					Excludes: &excludes,
				}); err != nil {
					record(err)
				}
				// Local locations are immutable; keep the same normalized location
				// while rotating the password so the update still takes the write lock.
				location := fmt.Sprintf("/srv/restic/concurrent-%d", w)
				if _, err := s.UpdateRepository(ctx, ownRepo.ID, UpdateRepositoryParams{
					Location: &location,
					Password: []byte(fmt.Sprintf("rotated-password-%d-%d", w, i)),
				}); err != nil {
					record(err)
				}

				run, err := s.CreateRun(ctx, CreateRunParams{
					RepoID:    repository.ID,
					BackupID:  &backup.ID,
					Operation: "backup",
				})
				if err != nil {
					record(err)
					continue
				}
				exitCode := i
				if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{
					Status:   RunStatusCompleted,
					ExitCode: &exitCode,
				}); err != nil {
					record(err)
				}

				token, _, err := s.CreateRepoToken(ctx, repository.ID,
					fmt.Sprintf("concurrent-token-%d-%d", w, i), i%2 == 0)
				if err != nil {
					record(err)
					continue
				}
				// Rotate and revoke are also read-then-write transactions.
				rotated, _, err := s.RotateRepoToken(ctx, token.ID)
				if err != nil {
					record(err)
					continue
				}
				if err := s.RevokeRepoToken(ctx, rotated.ID); err != nil {
					record(err)
				}
			}
		}(w)
	}

	for r := 0; r < readerCount; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			for i := 0; i < iterations*3; i++ {
				if _, err := s.ListRepositories(ctx); err != nil {
					record(err)
				}
				if _, err := s.ListBackups(ctx); err != nil {
					record(err)
				}
				if _, err := s.ListRunsByRepo(ctx, repository.ID); err != nil {
					record(err)
				}
				if _, err := s.ListRepoTokens(ctx, repository.ID); err != nil {
					record(err)
				}
				if _, err := s.ListRunningRuns(ctx); err != nil {
					record(err)
				}
				if _, err := s.VerifyRepoToken(ctx, seedTokens[i%len(seedTokens)]); err != nil {
					record(err)
				}
				if _, err := s.GetRepository(ctx, repository.ID); err != nil {
					record(err)
				}
			}
		}(r)
	}

	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("%d concurrent operation(s) failed, first error: %v", len(errs), errs[0])
	}

	backups, err := s.ListBackupsByRepo(ctx, repository.ID)
	if err != nil {
		t.Fatalf("ListBackupsByRepo() error = %v", err)
	}
	if want := writerCount * iterations; len(backups) != want {
		t.Fatalf("backups after concurrent writes = %d, want %d", len(backups), want)
	}
	runs, err := s.ListRunsByRepo(ctx, repository.ID)
	if err != nil {
		t.Fatalf("ListRunsByRepo() error = %v", err)
	}
	if want := writerCount * iterations; len(runs) != want {
		t.Fatalf("runs after concurrent writes = %d, want %d", len(runs), want)
	}
	for _, run := range runs {
		if run.Status != RunStatusCompleted || run.FinishedAt == nil {
			t.Fatalf("run %q left unfinished: status %q finished %v", run.ID, run.Status, run.FinishedAt)
		}
	}
	for _, backup := range backups {
		if !strings.HasSuffix(backup.Name, "-renamed") {
			t.Fatalf("backup %q was not updated by its writer", backup.Name)
		}
	}
	tokens, err := s.ListRepoTokens(ctx, repository.ID)
	if err != nil {
		t.Fatalf("ListRepoTokens() error = %v", err)
	}
	if want := 2 + writerCount*iterations; len(tokens) != want {
		t.Fatalf("tokens after concurrent writes = %d, want %d", len(tokens), want)
	}
	for _, token := range tokens[2:] { // skip the two seed tokens
		if !token.Revoked() {
			t.Fatalf("token %q was not revoked by its writer", token.Name)
		}
	}

	// Every writer updated its own repository in every iteration.
	repositories, err := s.ListRepositories(ctx)
	if err != nil {
		t.Fatalf("ListRepositories() error = %v", err)
	}
	if want := 1 + writerCount; len(repositories) != want {
		t.Fatalf("repositories after concurrent writes = %d, want %d", len(repositories), want)
	}
	for _, repo := range repositories {
		if !strings.HasPrefix(repo.Name, "concurrent-repo-") {
			continue
		}
		writer := strings.TrimPrefix(repo.Name, "concurrent-repo-")
		want := fmt.Sprintf("/srv/restic/concurrent-%s", writer)
		if repo.Location != want {
			t.Fatalf("repository %q location = %q, want %q (unchanged)", repo.Name, repo.Location, want)
		}
	}
}

// TestConcurrentOpenMigratesOnce starts several Stores on the same fresh file at
// the same time. BEGIN IMMEDIATE plus the in-transaction schema re-read means the
// loser of the race finds the migration applied and becomes a no-op, and the
// SQLITE_BUSY retry in Open absorbs the lock contention.
func TestConcurrentOpenMigratesOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := testDBPath(t)

	const openers = 5
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	stores := make([]*Store, openers)
	for i := 0; i < openers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s, err := Open(ctx, path, WithSecretKey(testKey(t)))
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
				return
			}
			stores[i] = s
		}(i)
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("%d concurrent Open() call(s) failed, first error: %v", len(errs), errs[0])
	}
	for i, s := range stores {
		if s == nil {
			t.Fatalf("opener %d returned no Store", i)
		}
		defer s.Close()
		version, err := s.SchemaVersion(ctx)
		if err != nil || version != len(migrations) {
			t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
		}
	}
	// The schema exists exactly once: a second Migrate is a no-op.
	applied, err := stores[0].Migrate(ctx)
	if err != nil || applied != 0 {
		t.Fatalf("Migrate() after concurrent Open = %d, %v, want 0, nil", applied, err)
	}
}

// TestConcurrentTokenVerification hammers verification while a token is rotated
// and revoked. Verification must never return a plaintext-derived partial
// result: it either succeeds or fails with the documented sentinel.
func TestConcurrentTokenVerification(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "concurrent-token")
	token, plaintext, err := s.CreateRepoToken(ctx, repository.ID, "agent", false)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}

	const readers = 4
	var wg sync.WaitGroup
	stop := make(chan struct{})
	verificationErr := make(chan error, readers)

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := s.VerifyRepoToken(ctx, plaintext); err != nil && !isTokenSentinel(err) {
					verificationErr <- err
					return
				}
			}
		}()
	}

	// Rotate twice and revoke while the readers verify: each step invalidates the
	// previous plaintext, which is exactly the ErrTokenInvalid path.
	current := plaintext
	for i := 0; i < 2; i++ {
		rotated, next, err := s.RotateRepoToken(ctx, token.ID)
		if err != nil {
			t.Fatalf("RotateRepoToken() error = %v", err)
		}
		if rotated.TokenHash == "" || next == current {
			t.Fatalf("rotation %d did not change the secret", i)
		}
		current = next
	}
	if err := s.RevokeRepoToken(ctx, token.ID); err != nil {
		t.Fatalf("RevokeRepoToken() error = %v", err)
	}
	close(stop)
	wg.Wait()
	close(verificationErr)
	for err := range verificationErr {
		t.Fatalf("VerifyRepoToken() returned unexpected error: %v", err)
	}

	if _, err := s.VerifyRepoToken(ctx, current); err == nil {
		t.Fatal("VerifyRepoToken() succeeded on a revoked token")
	} else if !isTokenSentinel(err) {
		t.Fatalf("VerifyRepoToken(revoked) error = %v, want a token sentinel", err)
	}
}

func isTokenSentinel(err error) bool {
	return errors.Is(err, ErrTokenInvalid) || errors.Is(err, ErrTokenRevoked)
}

// TestConcurrentDeleteRepositoryAndCreateBackupNeverCascades races a
// repository delete against a backup insert. Because backups.repo_id cascades,
// the delete transaction must either observe the backup (ErrConflict, both rows
// intact) or win first so the insert fails with ErrConflict; it must never
// commit a successful delete that silently removes a concurrently created
// backup.
func TestConcurrentDeleteRepositoryAndCreateBackupNeverCascades(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	const iterations = 80

	for i := 0; i < iterations; i++ {
		repo, err := s.CreateRepository(ctx, CreateRepositoryParams{
			Name:     fmt.Sprintf("race-delete-repo-%d", i),
			Type:     RepoTypeLocal,
			Location: fmt.Sprintf("/srv/restic/race-delete-repo-%d", i),
			Origin:   RepoOriginAttach,
			Password: []byte("race-password"),
		})
		if err != nil {
			t.Fatalf("iteration %d CreateRepository() error = %v", i, err)
		}
		backupName := fmt.Sprintf("race-delete-backup-%d", i)
		start := make(chan struct{})
		var (
			wg        sync.WaitGroup
			deleteErr error
			createErr error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			deleteErr = s.DeleteRepository(ctx, repo.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, createErr = s.CreateBackup(ctx, CreateBackupParams{
				Name:    backupName,
				RepoID:  repo.ID,
				Sources: []string{"/data"},
			})
		}()
		close(start)
		wg.Wait()

		_, repoErr := s.GetRepository(ctx, repo.ID)
		repoExists := repoErr == nil
		if repoErr != nil && !errors.Is(repoErr, ErrNotFound) {
			t.Fatalf("iteration %d GetRepository() error = %v", i, repoErr)
		}
		_, backupErr := s.GetBackupByName(ctx, backupName)
		backupExists := backupErr == nil
		if backupErr != nil && !errors.Is(backupErr, ErrNotFound) {
			t.Fatalf("iteration %d GetBackupByName() error = %v", i, backupErr)
		}

		switch {
		case deleteErr == nil:
			if repoExists {
				t.Fatalf("iteration %d delete succeeded but repository remains", i)
			}
			if backupExists {
				t.Fatalf("iteration %d delete succeeded and backup remains: %v", i, createErr)
			}
			if !errors.Is(createErr, ErrConflict) {
				t.Fatalf("iteration %d delete won but CreateBackup() error = %v, want ErrConflict", i, createErr)
			}
		case errors.Is(deleteErr, ErrConflict):
			if !repoExists {
				t.Fatalf("iteration %d delete conflicted but repository is gone", i)
			}
			if !backupExists {
				t.Fatalf("iteration %d delete conflicted but backup is missing (createErr=%v)", i, createErr)
			}
			if createErr != nil {
				t.Fatalf("iteration %d delete conflicted but CreateBackup() error = %v", i, createErr)
			}
		default:
			t.Fatalf("iteration %d DeleteRepository() error = %v, want nil or ErrConflict (createErr=%v)",
				i, deleteErr, createErr)
		}
	}
}

// TestConcurrentDeleteSourceAndCreateBackupNeverCascades races a source delete
// against a backup insert bound to that source. The delete transaction must see
// the concurrent backup and return ErrConflict naming it, or win first so the
// insert fails; it must never delete while leaving a dangling/unbound backup.
func TestConcurrentDeleteSourceAndCreateBackupNeverCascades(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "race-source-delete-repo")
	const iterations = 80

	for i := 0; i < iterations; i++ {
		source, err := s.CreateSource(ctx, CreateSourceParams{
			Name:  fmt.Sprintf("race-delete-source-%d", i),
			Paths: []string{fmt.Sprintf("/data/race-source-%d", i)},
		})
		if err != nil {
			t.Fatalf("iteration %d CreateSource() error = %v", i, err)
		}
		backupName := fmt.Sprintf("race-source-backup-%d", i)
		start := make(chan struct{})
		var (
			wg        sync.WaitGroup
			deleteErr error
			createErr error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			deleteErr = s.DeleteSource(ctx, source.ID)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, createErr = s.CreateBackup(ctx, CreateBackupParams{
				Name:     backupName,
				RepoID:   repo.ID,
				SourceID: source.ID,
				Sources:  source.Paths,
			})
		}()
		close(start)
		wg.Wait()

		_, sourceErr := s.GetSource(ctx, source.ID)
		sourceExists := sourceErr == nil
		if sourceErr != nil && !errors.Is(sourceErr, ErrNotFound) {
			t.Fatalf("iteration %d GetSource() error = %v", i, sourceErr)
		}
		_, backupErr := s.GetBackupByName(ctx, backupName)
		backupExists := backupErr == nil
		if backupErr != nil && !errors.Is(backupErr, ErrNotFound) {
			t.Fatalf("iteration %d GetBackupByName() error = %v", i, backupErr)
		}

		switch {
		case deleteErr == nil:
			if sourceExists {
				t.Fatalf("iteration %d delete succeeded but source remains", i)
			}
			if backupExists {
				t.Fatalf("iteration %d delete succeeded and backup remains: %v", i, createErr)
			}
			if !errors.Is(createErr, ErrConflict) {
				t.Fatalf("iteration %d delete won but CreateBackup() error = %v, want ErrConflict", i, createErr)
			}
		case errors.Is(deleteErr, ErrConflict):
			if !sourceExists {
				t.Fatalf("iteration %d delete conflicted but source is gone", i)
			}
			if !backupExists {
				t.Fatalf("iteration %d delete conflicted but backup is missing (createErr=%v)", i, createErr)
			}
			if createErr != nil {
				t.Fatalf("iteration %d delete conflicted but CreateBackup() error = %v", i, createErr)
			}
			if !strings.Contains(deleteErr.Error(), backupName) {
				t.Fatalf("iteration %d conflict error = %v, want backup name %q", i, deleteErr, backupName)
			}
		default:
			t.Fatalf("iteration %d DeleteSource() error = %v, want nil or ErrConflict (createErr=%v)",
				i, deleteErr, createErr)
		}
	}
}

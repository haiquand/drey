package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// TestConcurrentReadsAndWrites exercises the WAL + busy_timeout configuration:
// several goroutines write while others read, and no operation may fail with a
// database lock error (the writer waits instead of returning SQLITE_BUSY).
func TestConcurrentReadsAndWrites(t *testing.T) {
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

	for w := 0; w < writerCount; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				plan, err := s.CreatePlan(ctx, CreatePlanParams{
					Name:    fmt.Sprintf("concurrent-plan-%d-%d", w, i),
					RepoID:  repository.ID,
					Sources: []string{"/data"},
				})
				if err != nil {
					record(err)
					continue
				}
				run, err := s.CreateRun(ctx, CreateRunParams{
					RepoID:    repository.ID,
					PlanID:    &plan.ID,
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
				if _, _, err := s.CreateRepoToken(ctx, repository.ID,
					fmt.Sprintf("concurrent-token-%d-%d", w, i), i%2 == 0); err != nil {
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
				if _, err := s.ListPlans(ctx); err != nil {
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

	plans, err := s.ListPlansByRepo(ctx, repository.ID)
	if err != nil {
		t.Fatalf("ListPlansByRepo() error = %v", err)
	}
	if want := writerCount * iterations; len(plans) != want {
		t.Fatalf("plans after concurrent writes = %d, want %d", len(plans), want)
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
	tokens, err := s.ListRepoTokens(ctx, repository.ID)
	if err != nil {
		t.Fatalf("ListRepoTokens() error = %v", err)
	}
	if want := 2 + writerCount*iterations; len(tokens) != want {
		t.Fatalf("tokens after concurrent writes = %d, want %d", len(tokens), want)
	}
}

// TestConcurrentTokenVerification hammers verification while a token is rotated
// and revoked. Verification must never return a plaintext-derived partial
// result: it either succeeds or fails with the documented sentinel.
func TestConcurrentTokenVerification(t *testing.T) {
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

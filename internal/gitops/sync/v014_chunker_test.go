package sync

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/store"
)

func TestApplyCopyChunkerParamsFromOrderRESTAndRedaction(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	ctx := context.Background()

	var initOrder []string
	var capturedOpts map[string]core.InitOptions
	capturedOpts = make(map[string]core.InitOptions)

	const (
		srcPass     = "sync-chunker-src-pass"
		srcRestPass = "sync-chunker-src-rest-pass"
		dstPass     = "sync-chunker-dst-pass"
	)

	engine := env.newEngine(WithRepoInitializerWithOptions(func(_ context.Context, repo core.Repository, opts core.InitOptions) error {
		initOrder = append(initOrder, repo.Location)
		capturedOpts[repo.Location] = opts
		return nil
	}))

	syncRow, err := env.st.CreateGitSync(ctx, store.CreateGitSyncParams{
		Name: "chunker-sync", RepoURL: "https://example.com/repo.git", Branch: "main",
	})
	if err != nil {
		t.Fatal(err)
	}

	primaryPath := filepath.Join(t.TempDir(), "primary")
	coldPath := filepath.Join(t.TempDir(), "cold")

	// Target "cold" is intentionally declared BEFORE source "primary" in the bundle.
	bundle := &declarative.Bundle{
		Repositories: []declarative.RepositorySpec{
			{Name: "cold", Type: "local", Location: coldPath, Password: dstPass, CopyChunkerParamsFrom: "primary"},
			{Name: "primary", Type: "local", Location: primaryPath, Password: srcPass},
		},
	}
	if err := engine.validateBundle(ctx, syncRow, bundle, nil); err != nil {
		t.Fatalf("validateBundle(reversed) error = %v", err)
	}
	runner := &applyRunner{
		engine: engine,
		computed: &computedPlan{
			cfg:    syncRow,
			bundle: bundle,
			plan: &SyncPlan{
				SyncID:   syncRow.ID,
				SyncName: syncRow.Name,
				Items: []PlanItem{
					{EntityType: string(declarative.EntityRepositories), Name: "cold", Action: ActionCreate},
					{EntityType: string(declarative.EntityRepositories), Name: "primary", Action: ActionCreate},
				},
			},
		},
		plan: &SyncPlan{
			SyncID:   syncRow.ID,
			SyncName: syncRow.Name,
			Items: []PlanItem{
				{EntityType: string(declarative.EntityRepositories), Name: "cold", Action: ActionCreate},
				{EntityType: string(declarative.EntityRepositories), Name: "primary", Action: ActionCreate},
			},
		},
		redactor: &redactor{},
		result:   &ApplyResult{},
	}
	if _, err := runner.run(ctx); err != nil {
		t.Fatalf("applyRunner.run(reversed) error = %v", err)
	}
	if len(initOrder) != 2 || initOrder[0] != primaryPath || initOrder[1] != coldPath {
		t.Fatalf("init order = %v, want [%s %s]", initOrder, primaryPath, coldPath)
	}
	if capturedOpts[coldPath].CopyChunkerParamsFrom == nil || capturedOpts[coldPath].CopyChunkerParamsFrom.Location != primaryPath {
		t.Fatalf("cold CopyChunkerParamsFrom = %+v, want %s", capturedOpts[coldPath].CopyChunkerParamsFrom, primaryPath)
	}

	// REST source repo injects RESTIC_REST_* via env and redacts secrets on failure.
	if _, err := env.st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "rest-src", Type: store.RepoTypeREST, Location: "rest:https://src.example.com/repo",
		Origin: store.RepoOriginAttach, Password: []byte(srcPass),
		RestUsername: "rest-user", RestPassword: []byte(srcRestPass),
	}); err != nil {
		t.Fatal(err)
	}
	failEngine := env.newEngine(WithRepoInitializerWithOptions(func(_ context.Context, _ core.Repository, opts core.InitOptions) error {
		if opts.CopyChunkerParamsFrom == nil {
			t.Fatal("expected CopyChunkerParamsFrom for rest-src")
		}
		joined := strings.Join(opts.CopyChunkerParamsFrom.Env, " ")
		if !strings.Contains(joined, "RESTIC_REST_USERNAME=rest-user") || !strings.Contains(joined, "RESTIC_REST_PASSWORD="+srcRestPass) {
			t.Fatalf("missing source REST env: %v", opts.CopyChunkerParamsFrom.Env)
		}
		return errors.New("boom src=" + srcPass + " rest=" + srcRestPass + " dst=" + dstPass)
	}))
	failRedactor := &redactor{}
	failRunner := &applyRunner{
		engine:   failEngine,
		computed: &computedPlan{cfg: syncRow, plan: &SyncPlan{SyncID: syncRow.ID, SyncName: syncRow.Name}},
		redactor: failRedactor,
		result:   &ApplyResult{},
	}
	err = failRunner.applyRepository(ctx, declarative.RepositorySpec{
		Name: "rest-cold", Type: "local", Location: filepath.Join(t.TempDir(), "rest-cold"),
		Password: dstPass, CopyChunkerParamsFrom: "rest-src",
	})
	if err == nil {
		t.Fatal("expected init failure")
	}
	safeErr := failRedactor.scrub(err.Error())
	for _, secret := range []string{srcPass, srcRestPass, dstPass} {
		if strings.Contains(safeErr, secret) {
			t.Fatalf("redacted error leaked %q: %s", secret, safeErr)
		}
	}

	// Unknown copy_chunker_params_from fails validation cleanly.
	unknownBundle := &declarative.Bundle{
		Repositories: []declarative.RepositorySpec{
			{Name: "orphan", Type: "local", Location: filepath.Join(t.TempDir(), "orphan"), Password: dstPass, CopyChunkerParamsFrom: "no-such-repo"},
		},
	}
	if err := engine.validateBundle(ctx, syncRow, unknownBundle, nil); err == nil || !strings.Contains(err.Error(), "no-such-repo") {
		t.Fatalf("expected unknown source error, got %v", err)
	}
}

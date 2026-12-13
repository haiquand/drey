package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/haiquand/drey/internal/store"
)

// errNilStore reports a missing store during recovery.
var errNilStore = errors.New("api: store is required for run recovery")

// RecoverRuns closes runs that a previous server process left in "running" state
// by marking them interrupted. It is meant to run exactly once during startup,
// before the HTTP API serves traffic.
//
// Recovery never re-runs a backup and never unlocks a repository: both would act
// on the repository without an operator asking for it. The returned count is the
// number of runs that were marked interrupted.
func RecoverRuns(ctx context.Context, st *store.Store, logger *slog.Logger) (int64, error) {
	if st == nil {
		return 0, errNilStore
	}
	recovered, err := st.MarkInterruptedRuns(ctx)
	if err != nil {
		return 0, err
	}
	recoveredProcedureRuns, err := st.MarkInterruptedProcedureRuns(ctx)
	if err != nil {
		return recovered, err
	}
	if logger != nil {
		if recovered > 0 {
			logger.Warn("marked interrupted runs from a previous process as interrupted; they are not re-run automatically",
				"runs", recovered)
		}
		if recoveredProcedureRuns > 0 {
			logger.Warn("marked interrupted procedure runs and steps from a previous process as interrupted",
				"procedure_runs", recoveredProcedureRuns)
		}
	}
	return recovered + recoveredProcedureRuns, nil
}

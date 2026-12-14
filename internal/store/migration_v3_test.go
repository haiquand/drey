package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
)

func applyMigrationForTest(t *testing.T, db *sql.DB, migration migration) {
	t.Helper()
	for _, stmt := range migration.statements {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			t.Fatalf("apply migration %d statement error = %v", migration.version, err)
		}
	}
	if _, err := db.ExecContext(context.Background(), `PRAGMA user_version = `+strconv.Itoa(migration.version)); err != nil {
		t.Fatalf("set user_version %d error = %v", migration.version, err)
	}
}

func TestMigrationV4CreatesNewColumnsAndDropsSchedules(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	if version, err := s.SchemaVersion(ctx); err != nil || version != 4 {
		t.Fatalf("SchemaVersion() = %d, %v, want 4", version, err)
	}
	for _, table := range []string{"procedures", "procedure_runs", "procedure_step_runs", "hooks"} {
		var name string
		if err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name); err != nil {
			t.Fatalf("table %q missing: %v", table, err)
		}
	}
	var schedules int
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schedules'`).Scan(&schedules); err != nil {
		t.Fatalf("count schedules table error = %v", err)
	}
	if schedules != 0 {
		t.Fatal("schedules table still exists after migration v4")
	}
	for _, tableColumn := range []struct{ table, column string }{
		{"plans", "schedule_json"},
		{"procedures", "schedule_json"},
		{"procedure_runs", "warnings_json"},
	} {
		if !tableHasColumn(t, s, tableColumn.table, tableColumn.column) {
			t.Fatalf("column %s.%s missing", tableColumn.table, tableColumn.column)
		}
	}
	for _, index := range []string{
		"idx_procedure_runs_status",
		"idx_procedure_runs_procedure_id",
		"idx_procedure_runs_schedule_id",
		"idx_procedure_step_runs_status",
		"idx_procedure_step_runs_run_id",
		"idx_hooks_enabled",
	} {
		var name string
		if err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&name); err != nil {
			t.Fatalf("index %q missing: %v", index, err)
		}
	}
}

func tableHasColumn(t *testing.T, s *Store, table, column string) bool {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), `PRAGMA table_info(`+table+`)`)
	if err != nil {
		t.Fatalf("PRAGMA table_info(%s) error = %v", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid        int
			name       string
			ctype      string
			notnull    int
			defaultV   sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &defaultV, &primaryKey); err != nil {
			t.Fatalf("scan table_info(%s) error = %v", table, err)
		}
		if name == column {
			return true
		}
	}
	return false
}

func TestMigrationV3PreservesV2Rows(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v2.db")

	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	applyMigrationForTest(t, raw, migrations[0])
	applyMigrationForTest(t, raw, migrations[1])
	if _, err := raw.ExecContext(ctx, `INSERT INTO repositories
		(id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
		VALUES ('repo-v2', 'legacy', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy repository error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO plans (id, name, repo_id, created_at, updated_at)
		VALUES ('plan-v2', 'legacy-plan', 'repo-v2', 1, 1)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy plan error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO runs
		(id, plan_id, repo_id, operation, status, started_at)
		VALUES ('run-v2', 'plan-v2', 'repo-v2', 'backup', 'completed', 1)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy run error = %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close legacy database error = %v", err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v2 error = %v", err)
	}
	defer s.Close()

	if version, err := s.SchemaVersion(ctx); err != nil || version != 4 {
		t.Fatalf("SchemaVersion() = %d, %v, want 4", version, err)
	}
	run, err := s.GetRun(ctx, "run-v2")
	if err != nil {
		t.Fatalf("GetRun(legacy) error = %v", err)
	}
	if run.PlanID == nil || *run.PlanID != "plan-v2" {
		t.Fatalf("legacy run PlanID = %v, want plan-v2", run.PlanID)
	}
	if _, err := s.GetRepository(ctx, "repo-v2"); err != nil {
		t.Fatalf("GetRepository(legacy) error = %v", err)
	}

	procedure := createTestProcedure(t, s, "post-migration")
	schedule := createTestSchedule(t, s, procedure, "post-migration-schedule")
	procedureRun := createTestProcedureRun(t, s, procedure, schedule, ProcedureTriggerSchedule)
	if procedureRun.ScheduleID == nil || *procedureRun.ScheduleID != schedule.ID {
		t.Fatalf("new procedure run schedule = %v, want %s", procedureRun.ScheduleID, schedule.ID)
	}
}

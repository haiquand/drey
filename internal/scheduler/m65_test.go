package scheduler

import (
	"testing"
	"time"

	"github.com/haiquand/drey/internal/store"
)

func TestSchedulerNextBackupRun(t *testing.T) {
	fixed := time.Date(2026, 1, 15, 1, 30, 0, 0, time.UTC)
	fake := newFakeStore()
	fake.setBackups(
		store.Backup{
			ID: "backup-late", Name: "late",
			Schedule: store.Schedule{Enabled: true, CronExpr: "0 3 * * *", Timezone: "UTC"},
		},
		store.Backup{
			ID: "backup-soon", Name: "soon",
			Schedule: store.Schedule{Enabled: true, CronExpr: "0 2 * * *", Timezone: "UTC"},
		},
	)
	unstarted, err := New(fake, &fakeTrigger{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := unstarted.NextBackupRun(); ok {
		t.Fatal("NextBackupRun() on unstarted scheduler returned ok")
	}

	scheduler := startScheduler(t, fake, &fakeTrigger{}, WithClock(func() time.Time { return fixed }))
	next, ok := scheduler.NextBackupRun()
	if !ok {
		t.Fatal("NextBackupRun() = not found, want earliest backup schedule")
	}
	want := time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC)
	if next.BackupID != "backup-soon" || next.BackupName != "soon" || !next.NextRunAt.Equal(want) {
		t.Fatalf("NextBackupRun() = %+v, want backup-soon at %v", next, want)
	}
}

package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/logging"
)

func TestDispatcherRecordFailureLogsErrorWithoutSecret(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	d := &Dispatcher{
		logger: logging.NewLogger(&buf, logging.LevelTrace, logging.FormatJSON),
		now:    func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) },
	}
	d.record(Event{
		HookID:     "h1",
		HookName:   "notify",
		Trigger:    TriggerFailure,
		RunID:      "r1",
		Status:     "failed",
		StatusCode: 500,
		Duration:   12 * time.Millisecond,
		Err:        errors.New("remote returned 500"),
	})
	var entry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &entry); err != nil {
		t.Fatalf("invalid JSON log: %v (%s)", err, buf.String())
	}
	if entry["level"] != "ERROR" || entry["msg"] != "hook delivery failed" {
		t.Fatalf("expected ERROR hook delivery failed, got %+v", entry)
	}
}

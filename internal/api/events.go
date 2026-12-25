package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/logging"
	"github.com/haiquand/drey/internal/store"
)

// handleRunEvents streams a run's events as Server-Sent Events.
//
// The stream ends on a terminal event (run.completed / run.failed), when the
// client disconnects, or when the stored run reaches a terminal status. The
// periodic status poll makes late subscribers deterministic: a client that
// connects after restic finished still receives one terminal event instead of
// waiting forever for events it missed.
func (s *Server) handleRunEvents(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "runID")
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal_error", "streaming is not supported")
		return
	}

	if run.Status.Terminal() {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		term := terminalEvent(run)
		if err := writeSSE(w, term); err == nil {
			flusher.Flush()
			logging.Trace(r.Context(), s.logger, "sse event sent",
				"run_id", runID,
				"event_type", string(term.Type),
				"status", string(term.Status),
			)
		}
		return
	}

	// Subscribe before flushing the response headers: once a client has received
	// the headers, the subscription is guaranteed to be active, so no event can
	// be missed between "request accepted" and "listening".
	sub := s.events.SubscribeRun(r.Context(), runID, core.DefaultEventBuffer)
	defer sub.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ticker := time.NewTicker(ssePollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			// Client disconnected: the deferred Close releases the subscription.
			return
		case event, open := <-sub.C():
			if !open {
				return
			}
			if err := writeSSE(w, event); err != nil {
				return
			}
			flusher.Flush()
			logging.Trace(r.Context(), s.logger, "sse event sent",
				"run_id", runID,
				"event_type", string(event.Type),
				"sequence", event.Sequence,
				"status", string(event.Status),
			)
			if isTerminalEventType(event.Type) {
				return
			}
		case <-ticker.C:
			latest, err := s.store.GetRun(r.Context(), runID)
			if err != nil {
				return
			}
			if latest.Status.Terminal() {
				term := terminalEvent(latest)
				if err := writeSSE(w, term); err == nil {
					flusher.Flush()
					logging.Trace(r.Context(), s.logger, "sse event sent",
						"run_id", runID,
						"event_type", string(term.Type),
						"status", string(term.Status),
					)
				}
				return
			}
		}
	}
}

func isTerminalEventType(eventType core.EventType) bool {
	return eventType == core.EventRunCompleted || eventType == core.EventRunFailed
}

// terminalEvent synthesises the closing event from the stored run. It is used
// for runs that finished before the subscriber connected and as a safety net for
// a lost terminal event.
func terminalEvent(run *store.Run) core.Event {
	event := core.Event{
		RunID:      run.ID,
		Operation:  core.Operation(run.Operation),
		SnapshotID: run.SnapshotID,
	}
	if run.ExitCode != nil {
		event.ExitCode = *run.ExitCode
	}
	switch run.Status {
	case store.RunStatusCompleted, store.RunStatusCompletedWithWarnings:
		event.Type = core.EventRunCompleted
		event.Status = coreStatus(run.Status)
		event.Message = "completed"
		if run.Status == store.RunStatusCompletedWithWarnings {
			event.Message = "completed with warnings"
		}
	default:
		event.Type = core.EventRunFailed
		event.Status = core.StatusFailed
		event.Message = strings.TrimSpace(run.ErrorMsg)
		if event.Message == "" {
			event.Message = string(run.Status)
		}
	}
	return event
}

// writeSSE writes one Server-Sent Event frame: an event line, one data line per
// JSON line, and the blank line that terminates the frame.
func writeSSE(w io.Writer, event core.Event) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	var frame strings.Builder
	fmt.Fprintf(&frame, "event: %s\n", event.Type)
	for _, line := range strings.Split(string(payload), "\n") {
		fmt.Fprintf(&frame, "data: %s\n", line)
	}
	frame.WriteString("\n")
	_, err = io.WriteString(w, frame.String())
	return err
}

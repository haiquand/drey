package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/logging"
)

type activeRunHandle struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	reason string
}

func (h *activeRunHandle) cancelWith(reason string) {
	h.mu.Lock()
	if h.reason == "" {
		h.reason = reason
	}
	cancel := h.cancel
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (h *activeRunHandle) getReason() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reason
}

// maxConcurrentListDir bounds concurrent fs.list_dir scans per agent session so
// slow or flooded directory listings cannot exhaust memory, FDs, or goroutines.
const maxConcurrentListDir = 4

type session struct {
	client    *agentClient
	conn      *websocket.Conn
	ctx       context.Context
	cancel    context.CancelFunc
	heartbeat time.Duration

	pingStop     chan struct{}
	stopPingOnce sync.Once
	pingSeq      atomic.Int64

	pendingMu    sync.Mutex
	pendingNonce string
	pendingAt    time.Time

	writeMu sync.Mutex

	activeMu     sync.Mutex
	active       map[string]*activeRunHandle
	runsIdle     chan struct{}
	shuttingDown bool

	listDirSem    chan struct{}
	listDirMu     sync.Mutex
	listDirClosed bool
	listDirWG     sync.WaitGroup
	listDirFn     func(context.Context, agentproto.ListDirRequestPayload) agentproto.ListDirResponsePayload
}

func (c *agentClient) serveSession(parent context.Context, conn *websocket.Conn, heartbeat time.Duration) error {
	if heartbeat <= 0 {
		heartbeat = defaultHeartbeat
	}
	sctx, cancel := context.WithCancel(context.Background())
	s := &session{
		client:     c,
		conn:       conn,
		ctx:        sctx,
		cancel:     cancel,
		heartbeat:  heartbeat,
		pingStop:   make(chan struct{}),
		active:     make(map[string]*activeRunHandle),
		listDirSem: make(chan struct{}, maxConcurrentListDir),
	}

	readDone := make(chan error, 1)
	go func() {
		readDone <- s.readLoop()
	}()
	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		s.pingLoop()
	}()

	var serveErr error
	select {
	case err := <-readDone:
		serveErr = err
		s.cancel()
		s.cancelAllRuns("connection lost")
		s.waitRuns(c.opts.GracefulTimeout)
		_ = s.conn.CloseNow()
	case <-parent.Done():
		s.gracefulShutdown()
		select {
		case <-readDone:
		case <-time.After(c.opts.CloseTimeout):
			_ = s.conn.CloseNow()
			select {
			case <-readDone:
			case <-time.After(c.opts.CloseTimeout):
			}
		}
		serveErr = nil
	}

	s.stopPing()
	s.cancel()
	select {
	case <-pingDone:
	case <-time.After(c.opts.CloseTimeout):
	}
	s.waitListDir(c.opts.CloseTimeout)
	_ = s.conn.CloseNow()
	return serveErr
}

func (s *session) stopPing() {
	s.stopPingOnce.Do(func() { close(s.pingStop) })
}

func (s *session) gracefulShutdown() {
	s.activeMu.Lock()
	s.shuttingDown = true
	handles := make([]*activeRunHandle, 0, len(s.active))
	for _, h := range s.active {
		handles = append(handles, h)
	}
	s.activeMu.Unlock()

	s.stopPing()
	for _, h := range handles {
		h.cancelWith("agent shutting down")
	}
	s.waitRuns(s.client.opts.GracefulTimeout)

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- s.conn.Close(websocket.StatusNormalClosure, "agent shutting down")
	}()
	select {
	case <-closeDone:
	case <-time.After(s.client.opts.CloseTimeout):
		_ = s.conn.CloseNow()
	}
	s.cancel()
}

func (s *session) waitRuns(timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = defaultGracefulTO
	}
	s.activeMu.Lock()
	if len(s.active) == 0 {
		s.activeMu.Unlock()
		return true
	}
	idle := s.runsIdle
	s.activeMu.Unlock()
	if idle == nil {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-idle:
		return true
	case <-timer.C:
		return false
	}
}

func (s *session) writeFrame(frame *agentproto.Frame) error {
	data, err := agentproto.Encode(frame)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, s.client.opts.WriteTimeout)
	defer cancel()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.conn.Write(ctx, websocket.MessageText, data)
}

func (s *session) readLoop() error {
	readTimeout := s.heartbeat * 3
	if readTimeout <= 0 {
		readTimeout = 3 * defaultHeartbeat
	}
	for {
		frame, err := readConnFrame(s.ctx, s.conn, readTimeout)
		if err != nil {
			if s.ctx.Err() != nil {
				return s.ctx.Err()
			}
			return err
		}
		switch frame.Type {
		case agentproto.FramePing:
			payload, err := agentproto.DecodePayload[agentproto.PingPayload](frame)
			if err != nil {
				return errors.New("invalid ping frame")
			}
			logging.Trace(s.ctx, s.client.logger, "agent ws ping received", "nonce", payload.Nonce)
			pong, err := agentproto.NewFrame(agentproto.FramePong, agentproto.PongPayload{Nonce: payload.Nonce})
			if err != nil {
				return errors.New("failed to encode pong frame")
			}
			if err := s.writeFrame(pong); err != nil {
				if s.ctx.Err() != nil {
					return s.ctx.Err()
				}
				return err
			}
			logging.Trace(s.ctx, s.client.logger, "agent ws pong sent", "nonce", payload.Nonce)
		case agentproto.FramePong:
			payload, err := agentproto.DecodePayload[agentproto.PongPayload](frame)
			if err != nil {
				return errors.New("invalid pong frame")
			}
			logging.Trace(s.ctx, s.client.logger, "agent ws pong received", "nonce", payload.Nonce)
			s.clearPendingPong()
		case agentproto.FrameRunDispatch:
			dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](frame)
			if err != nil {
				s.client.logger.Warn("ignoring invalid run.dispatch frame",
					"error", redactSecrets(err.Error(), s.client.cfg.Token))
				continue
			}
			s.handleDispatch(dispatch)
		case agentproto.FrameRunCancel:
			payload, err := agentproto.DecodePayload[agentproto.RunCancelPayload](frame)
			if err != nil {
				s.client.logger.Warn("ignoring invalid run.cancel frame",
					"error", redactSecrets(err.Error(), s.client.cfg.Token))
				continue
			}
			s.cancelRun(payload.RunID, payload.Reason)
		case agentproto.FrameListDirRequest:
			payload, err := agentproto.DecodePayload[agentproto.ListDirRequestPayload](frame)
			if err != nil {
				s.client.logger.Warn("ignoring invalid fs.list_dir frame",
					"error", redactSecrets(err.Error(), s.client.cfg.Token))
				continue
			}
			s.dispatchListDir(payload)
		default:
			// Ignore duplicate or unexpected server frames without tearing down
			// an otherwise healthy control connection.
		}
	}
}

func (s *session) dispatchListDir(req agentproto.ListDirRequestPayload) {
	if s.listDirSem == nil {
		s.sendListDirBusy(req.ReqID)
		return
	}
	select {
	case s.listDirSem <- struct{}{}:
	default:
		// Reject immediately instead of blocking readLoop or spawning unbounded goroutines.
		s.sendListDirBusy(req.ReqID)
		return
	}
	s.listDirMu.Lock()
	if s.listDirClosed {
		s.listDirMu.Unlock()
		<-s.listDirSem
		return
	}
	s.listDirWG.Add(1)
	s.listDirMu.Unlock()
	go func() {
		defer s.listDirWG.Done()
		defer func() { <-s.listDirSem }()
		s.handleListDir(req)
	}()
}

func (s *session) sendListDirBusy(reqID string) {
	if s.ctx.Err() != nil {
		return
	}
	resp := agentproto.ListDirResponsePayload{
		ReqID:     reqID,
		ErrorCode: "busy",
		Error:     "too many concurrent directory listings",
	}
	frame, err := agentproto.NewFrame(agentproto.FrameListDirResponse, resp)
	if err != nil {
		s.client.logger.Warn("failed to encode fs.list_dir.result busy frame", "req_id", reqID)
		return
	}
	if err := s.writeFrame(frame); err != nil && s.ctx.Err() == nil {
		s.client.logger.Warn("failed to send fs.list_dir.result busy frame", "req_id", reqID,
			"error", redactSecrets(err.Error(), s.client.cfg.Token))
	}
}

func (s *session) waitListDir(timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = defaultCloseTO
	}
	s.listDirMu.Lock()
	s.listDirClosed = true
	s.listDirMu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.listDirWG.Wait()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func (s *session) handleListDir(req agentproto.ListDirRequestPayload) {
	ctx, cancel := context.WithTimeout(s.ctx, defaultListDirTimeout)
	defer cancel()
	fn := s.listDirFn
	if fn == nil {
		fn = listDir
	}
	resp := fn(ctx, req)
	if s.ctx.Err() != nil {
		return
	}
	frame, err := agentproto.NewFrame(agentproto.FrameListDirResponse, resp)
	if err != nil {
		s.client.logger.Warn("failed to encode fs.list_dir.result frame", "req_id", req.ReqID)
		return
	}
	if err := s.writeFrame(frame); err != nil && s.ctx.Err() == nil {
		s.client.logger.Warn("failed to send fs.list_dir.result frame", "req_id", req.ReqID,
			"error", redactSecrets(err.Error(), s.client.cfg.Token))
		return
	}
	s.client.logger.Debug("handled fs.list_dir request",
		"req_id", req.ReqID,
		"path", redactSecrets(req.Path, s.client.cfg.Token),
		"entries", len(resp.Entries),
	)
}

func (s *session) pingLoop() {
	interval := s.heartbeat
	if interval <= 0 {
		interval = defaultHeartbeat
	}
	liveness := interval * 3
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.pingStop:
			return
		case now := <-ticker.C:
			if s.pendingTimedOut(now, liveness) {
				s.client.logger.Warn("agent heartbeat timeout waiting for pong")
				s.cancel()
				return
			}
			nonce := fmt.Sprintf("%d-%d", now.UnixNano(), s.pingSeq.Add(1))
			frame, err := agentproto.NewFrame(agentproto.FramePing, agentproto.PingPayload{Nonce: nonce})
			if err != nil {
				s.cancel()
				return
			}
			// Record the pending pong before writing so a fast server reply
			// cannot clear an empty slot and then leave a stale pending entry.
			s.markPendingPong(nonce, now)
			if err := s.writeFrame(frame); err != nil {
				if s.ctx.Err() == nil {
					s.client.logger.Warn("failed to send heartbeat ping",
						"error", redactSecrets(err.Error(), s.client.cfg.Token))
				}
				s.cancel()
				return
			}
			logging.Trace(s.ctx, s.client.logger, "agent ws ping sent", "nonce", nonce)
		}
	}
}

func (s *session) markPendingPong(nonce string, now time.Time) {
	s.pendingMu.Lock()
	if s.pendingNonce == "" {
		s.pendingNonce = nonce
		s.pendingAt = now
	}
	s.pendingMu.Unlock()
}

func (s *session) clearPendingPong() {
	s.pendingMu.Lock()
	s.pendingNonce = ""
	s.pendingAt = time.Time{}
	s.pendingMu.Unlock()
}

func (s *session) pendingTimedOut(now time.Time, timeout time.Duration) bool {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	return s.pendingNonce != "" && now.Sub(s.pendingAt) >= timeout
}

func (s *session) handleDispatch(dispatch agentproto.RunDispatchPayload) {
	runCtx, cancel := context.WithCancel(s.ctx)
	handle := &activeRunHandle{cancel: cancel}

	s.activeMu.Lock()
	if s.shuttingDown {
		s.activeMu.Unlock()
		cancel()
		go s.sendRunResult(dispatch.RunID, "failed", -1, "", nil, "", "agent is shutting down", nil)
		return
	}
	if _, exists := s.active[dispatch.RunID]; exists {
		s.activeMu.Unlock()
		cancel()
		go s.sendRunResult(dispatch.RunID, "failed", -1, "", nil, "", "run id is already active", nil)
		return
	}
	if len(s.active) == 0 {
		s.runsIdle = make(chan struct{})
	}
	s.active[dispatch.RunID] = handle
	s.activeMu.Unlock()

	go func() {
		defer cancel()
		defer s.removeRun(dispatch.RunID, handle)
		s.client.executeRun(runCtx, s, dispatch, handle)
	}()
}

func (s *session) removeRun(runID string, handle *activeRunHandle) {
	s.activeMu.Lock()
	if s.active[runID] == handle {
		delete(s.active, runID)
		if len(s.active) == 0 && s.runsIdle != nil {
			close(s.runsIdle)
			s.runsIdle = nil
		}
	}
	s.activeMu.Unlock()
}

func (s *session) cancelRun(runID, reason string) {
	runID = strings.TrimSpace(runID)
	if strings.TrimSpace(reason) == "" {
		reason = "run canceled"
	}
	s.activeMu.Lock()
	handle := s.active[runID]
	s.activeMu.Unlock()
	if handle == nil {
		return
	}
	handle.cancelWith(reason)
	s.client.logger.Info("run cancel requested", "run_id", runID,
		"reason", redactSecrets(reason, s.client.cfg.Token))
}

func (s *session) cancelAllRuns(reason string) {
	if strings.TrimSpace(reason) == "" {
		reason = "connection lost"
	}
	s.activeMu.Lock()
	handles := make([]*activeRunHandle, 0, len(s.active))
	for _, h := range s.active {
		handles = append(handles, h)
	}
	s.activeMu.Unlock()
	for _, h := range handles {
		h.cancelWith(reason)
	}
}

func (s *session) sendRunEvent(runID string, ev core.Event, secrets []string) {
	// Terminal state is carried exclusively by run.result so the Hub emits a
	// single terminal event. Forward only non-terminal progress/status events.
	if !shouldForwardEvent(ev.Type) {
		return
	}
	payload := eventToProto(runID, ev, secrets)
	frame, err := agentproto.NewFrame(agentproto.FrameRunEvent, payload)
	if err != nil {
		s.client.logger.Warn("failed to encode run.event frame", "run_id", runID)
		return
	}
	if err := s.writeFrame(frame); err != nil {
		if s.ctx.Err() == nil {
			s.client.logger.Warn("failed to send run.event frame", "run_id", runID,
				"error", redactSecrets(err.Error(), secrets...))
		}
		s.cancel()
	}
}

func (s *session) sendRunResult(runID, status string, exitCode int, snapshotID string, summary json.RawMessage, output, errMsg string, secrets []string) {
	allSecrets := append([]string{s.client.cfg.Token}, secrets...)
	payload := agentproto.RunResultPayload{
		RunID:      runID,
		Status:     status,
		ExitCode:   exitCode,
		SnapshotID: snapshotID,
		Summary:    summary,
		Output:     redactSecrets(output, allSecrets...),
		Error:      redactSecrets(errMsg, allSecrets...),
	}
	frame, err := agentproto.NewFrame(agentproto.FrameRunResult, payload)
	if err != nil {
		payload.Summary = nil
		frame, err = agentproto.NewFrame(agentproto.FrameRunResult, payload)
	}
	if err != nil {
		s.client.logger.Warn("failed to encode run.result frame", "run_id", runID)
		return
	}
	if err := s.writeFrame(frame); err != nil {
		if s.ctx.Err() == nil {
			s.client.logger.Warn("failed to send run.result frame", "run_id", runID,
				"error", redactSecrets(err.Error(), allSecrets...))
		}
		s.cancel()
	}
}

func (c *agentClient) executeRun(runCtx context.Context, s *session, dispatch agentproto.RunDispatchPayload, handle *activeRunHandle) {
	secrets := dispatchSecrets(c.cfg.Token, dispatch)
	c.logger.Info("agent run started",
		"run_id", dispatch.RunID,
		"backup_id", dispatch.BackupID,
		"backup_name", dispatch.BackupName,
		"operation", dispatch.Operation,
	)

	logFinished := func(status string, exitCode int, snapshotID string) {
		level := slog.LevelInfo
		switch status {
		case "completed_with_warnings", "canceled":
			level = slog.LevelWarn
		case "failed", "interrupted":
			level = slog.LevelError
		}
		c.logger.Log(context.Background(), level, "agent run finished",
			"run_id", dispatch.RunID,
			"backup_id", dispatch.BackupID,
			"backup_name", dispatch.BackupName,
			"status", status,
			"exit_code", exitCode,
		)
	}
	if err := dispatch.Validate(); err != nil {
		logFinished("failed", -1, "")
		s.sendRunResult(dispatch.RunID, "failed", -1, "", nil, "", err.Error(), secrets)
		return
	}
	if strings.TrimSpace(dispatch.Operation) != string(core.OperationBackup) {
		msg := fmt.Sprintf("unsupported operation %q", dispatch.Operation)
		logFinished("failed", -1, "")
		s.sendRunResult(dispatch.RunID, "failed", -1, "", nil, "", msg, secrets)
		return
	}
	location, err := resolveRepoLocation(c.cfg.ServerURL, dispatch.RepoURL, dispatch.RepoAuth)
	if err != nil {
		logFinished("failed", -1, "")
		s.sendRunResult(dispatch.RunID, "failed", -1, "", nil, "", err.Error(), secrets)
		return
	}

	repo := core.Repository{
		Location: location,
		Password: dispatch.ResticPassword,
	}
	if strings.TrimSpace(dispatch.RestUsername) != "" && dispatch.RestPassword != "" {
		repo.Env = []string{
			"RESTIC_REST_USERNAME=" + dispatch.RestUsername,
			"RESTIC_REST_PASSWORD=" + dispatch.RestPassword,
		}
	}
	sub := c.bus.SubscribeRun(runCtx, dispatch.RunID, 256)
	defer sub.Close()

	type backupOutcome struct {
		result *core.BackupResult
		err    error
	}
	resultCh := make(chan backupOutcome, 1)
	go func() {
		result, err := c.runner.Backup(runCtx, repo, dispatchToBackupOptions(dispatch, c.getAgentName()))
		resultCh <- backupOutcome{result: result, err: err}
	}()

	var outcome backupOutcome
	gotResult := false
	subCh := sub.C()
	for !gotResult {
		select {
		case ev, ok := <-subCh:
			if !ok {
				subCh = nil
				continue
			}
			s.sendRunEvent(dispatch.RunID, ev, secrets)
		case outcome = <-resultCh:
			gotResult = true
		}
	}
	// The terminal core event is enqueued synchronously before Backup returns;
	// drain it before sending run.result so events stay ordered.
	for subCh != nil {
		select {
		case ev, ok := <-subCh:
			if !ok {
				subCh = nil
				continue
			}
			s.sendRunEvent(dispatch.RunID, ev, secrets)
		default:
			subCh = nil
		}
	}

	status, exitCode, snapshotID, summary, errMsg := classifyBackupOutcome(runCtx, outcome.result, outcome.err, handle.getReason())
	output := ""
	if outcome.result != nil {
		output = outcome.result.Output
	}
	if output == "" && errMsg != "" {
		output = errMsg
	}
	logFinished(status, exitCode, snapshotID)
	s.sendRunResult(dispatch.RunID, status, exitCode, snapshotID, summary, output, errMsg, secrets)
}

func dispatchToBackupOptions(dispatch agentproto.RunDispatchPayload, agentName string) core.BackupOptions {
	return core.BackupOptions{
		RunID:             dispatch.RunID,
		Paths:             append([]string(nil), dispatch.Sources...),
		Excludes:          append([]string(nil), dispatch.Excludes...),
		IExcludes:         append([]string(nil), dispatch.IExcludes...),
		ExcludeFiles:      append([]string(nil), dispatch.ExcludeFiles...),
		ExcludeCaches:     dispatch.ExcludeCaches,
		ExcludeIfPresent:  append([]string(nil), dispatch.ExcludeIfPresent...),
		ExcludeLargerThan: dispatch.ExcludeLargerThan,
		OneFileSystem:     dispatch.OneFileSystem,
		Host:              core.ResolveHost(dispatch.Host, agentName, ""),
		Compression:       dispatch.Compression,
		SkipIfUnchanged:   dispatch.SkipIfUnchanged,
		LimitUpload:       dispatch.LimitUpload,
		LimitDownload:     dispatch.LimitDownload,
		ReadConcurrency:   dispatch.ReadConcurrency,
		Tags:              append([]string(nil), dispatch.Tags...),
	}
}

func classifyBackupOutcome(runCtx context.Context, result *core.BackupResult, runErr error, cancelReason string) (status string, exitCode int, snapshotID string, summary json.RawMessage, errMsg string) {
	exitCode = -1
	if result != nil {
		exitCode = result.ExitCode
		snapshotID = result.SnapshotID
		if result.Summary != nil {
			if snapshotID == "" {
				snapshotID = result.Summary.SnapshotID
			}
			if data, err := json.Marshal(result.Summary); err == nil {
				summary = data
			}
		}
		if result.SkippedNoChanges {
			doc := map[string]any{}
			if len(summary) > 0 {
				_ = json.Unmarshal(summary, &doc)
			}
			doc["skipped_no_changes"] = true
			if data, err := json.Marshal(doc); err == nil {
				summary = data
			}
		}
		if snapshotID == "" && result.SnapshotID != "" {
			snapshotID = result.SnapshotID
		}
	}
	// A completed backup is terminal even if a late run.cancel raced with it:
	// never let a late cancel override a successful result.
	if result != nil && runErr == nil {
		switch result.Status {
		case core.StatusCompletedWithWarnings:
			return "completed_with_warnings", result.ExitCode, snapshotID, summary, ""
		case core.StatusCompleted:
			return "completed", result.ExitCode, snapshotID, summary, ""
		}
	}
	if runCtx.Err() != nil {
		if strings.TrimSpace(cancelReason) == "" {
			cancelReason = "run canceled"
		}
		return "canceled", exitCode, snapshotID, summary, cancelReason
	}
	if runErr != nil {
		return "failed", exitCode, snapshotID, summary, runErr.Error()
	}
	if result == nil {
		return "failed", -1, "", nil, "backup produced no result"
	}
	switch result.Status {
	case core.StatusFailed:
		return "failed", result.ExitCode, snapshotID, summary, "backup failed"
	default:
		return "failed", result.ExitCode, snapshotID, summary, fmt.Sprintf("backup ended with status %q", result.Status)
	}
}

func shouldForwardEvent(typ core.EventType) bool {
	switch typ {
	case core.EventRunStarted, core.EventRunProgress, core.EventRunSummary, core.EventRunWarning,
		core.EventType("run.log"):
		return true
	default:
		// Includes core.EventRunCompleted, core.EventRunFailed and the
		// canceled/interrupted terminal variants.
		return false
	}
}

func eventToProto(runID string, ev core.Event, secrets []string) agentproto.RunEventPayload {
	payload := agentproto.RunEventPayload{
		RunID:      runID,
		Type:       string(ev.Type),
		Timestamp:  ev.Time,
		Repository: redactSecrets(ev.Repository, secrets...),
		Operation:  string(ev.Operation),
		Message:    redactSecrets(ev.Message, secrets...),
		Level:      eventLevel(ev.Type),
		SnapshotID: ev.SnapshotID,
		Status:     string(ev.Status),
		ExitCode:   ev.ExitCode,
		Error:      redactSecrets(ev.Error, secrets...),
		StepID:     ev.StepID,
		Actor:      redactSecrets(ev.Actor, secrets...),
	}
	if ev.Progress != nil {
		files := make([]string, 0, len(ev.Progress.CurrentFiles))
		for _, file := range ev.Progress.CurrentFiles {
			files = append(files, redactSecrets(file, secrets...))
		}
		payload.Progress = &agentproto.Progress{
			PercentDone:    ev.Progress.PercentDone,
			TotalFiles:     ev.Progress.TotalFiles,
			FilesDone:      ev.Progress.FilesDone,
			TotalBytes:     ev.Progress.TotalBytes,
			BytesDone:      ev.Progress.BytesDone,
			SecondsElapsed: ev.Progress.SecondsElapsed,
			CurrentFiles:   files,
		}
	}
	if ev.Summary != nil {
		payload.Summary = &agentproto.BackupSummary{
			FilesNew:            ev.Summary.FilesNew,
			FilesChanged:        ev.Summary.FilesChanged,
			FilesUnmodified:     ev.Summary.FilesUnmodified,
			DirsNew:             ev.Summary.DirsNew,
			DirsChanged:         ev.Summary.DirsChanged,
			DirsUnmodified:      ev.Summary.DirsUnmodified,
			DataBlobs:           ev.Summary.DataBlobs,
			TreeBlobs:           ev.Summary.TreeBlobs,
			DataAdded:           ev.Summary.DataAdded,
			DataAddedPacked:     ev.Summary.DataAddedPacked,
			TotalFilesProcessed: ev.Summary.TotalFilesProcessed,
			TotalBytesProcessed: ev.Summary.TotalBytesProcessed,
			TotalDuration:       ev.Summary.TotalDuration,
			BackupStart:         ev.Summary.BackupStart,
			BackupEnd:           ev.Summary.BackupEnd,
			SnapshotID:          ev.Summary.SnapshotID,
			DryRun:              ev.Summary.DryRun,
		}
	}
	if len(ev.Warnings) > 0 {
		payload.Warnings = make([]agentproto.Warning, 0, len(ev.Warnings))
		for _, warning := range ev.Warnings {
			payload.Warnings = append(payload.Warnings, agentproto.Warning{
				Message: redactSecrets(warning.Message, secrets...),
				During:  redactSecrets(warning.During, secrets...),
				Item:    redactSecrets(warning.Item, secrets...),
				Source:  redactSecrets(warning.Source, secrets...),
			})
		}
	}
	return payload
}

func eventLevel(typ core.EventType) string {
	switch typ {
	case core.EventRunWarning:
		return "warning"
	case core.EventRunFailed:
		return "error"
	default:
		return "info"
	}
}

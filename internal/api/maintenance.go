package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// Maintenance is the optional restic capability set used by the snapshot
// browser, the file download, restore and unlock endpoints. It is kept separate
// from Restic so lightweight embedders (and tests focused on the JSON CRUD
// contract) are not forced to implement every operation; *core.Runner
// implements all of them.
type Maintenance interface {
	Ls(ctx context.Context, repo core.Repository, opts core.LsOptions) ([]core.TreeNode, error)
	Dump(ctx context.Context, repo core.Repository, opts core.DumpOptions, dst io.Writer) error
	Restore(ctx context.Context, repo core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error)
	Unlock(ctx context.Context, repo core.Repository, opts core.UnlockOptions) (*core.UnlockResult, error)
}

var _ Maintenance = (*core.Runner)(nil)

// maintenance returns the runner's maintenance capability, or a 501 error.
func (s *Server) maintenance() (Maintenance, error) {
	if runner, ok := s.restic.(Maintenance); ok {
		return runner, nil
	}
	return nil, huma.Error501NotImplemented("this server does not support snapshot browsing, restore or unlock")
}

// repositoryWithPassword loads a repository and opens its sealed restic
// password for the duration of one operation.
func (s *Server) repositoryWithPassword(ctx context.Context, repoID string) (*store.Repository, []byte, error) {
	repository, err := s.store.GetRepository(ctx, repoID)
	if err != nil {
		return nil, nil, apiError(err)
	}
	password, err := s.store.DecryptRepositoryPassword(repository)
	if err != nil {
		return nil, nil, apiError(err)
	}
	return repository, password, nil
}

// --- snapshot tree ----------------------------------------------------------

type snapshotTreeInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
	SnapID string `path:"snapId" doc:"restic snapshot id"`
	Path   string `query:"path" doc:"Optional path inside the snapshot"`
}

type snapshotTreeResponse struct {
	SnapshotID string          `json:"snapshot_id"`
	Path       string          `json:"path,omitempty"`
	Nodes      []core.TreeNode `json:"nodes"`
}

type snapshotTreeOutput struct{ Body snapshotTreeResponse }

func (s *Server) listSnapshotTree(ctx context.Context, in *snapshotTreeInput) (*snapshotTreeOutput, error) {
	runner, err := s.maintenance()
	if err != nil {
		return nil, err
	}
	repository, password, err := s.repositoryWithPassword(ctx, in.RepoID)
	if err != nil {
		return nil, err
	}
	snapshotID, err := validateSnapshotID(in.SnapID)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	snapshotPath, err := validateSnapshotPath("path", in.Path, false)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}

	target, restSecret, err := BuildResticRepository(s.store, repository, password)
	if err != nil {
		return nil, apiError(err)
	}
	nodes, err := runner.Ls(ctx, target, core.LsOptions{SnapshotID: snapshotID, Path: snapshotPath})
	if err != nil {
		return nil, apiResticStatusError(http.StatusBadGateway, err, password, restSecret)
	}
	if nodes == nil {
		nodes = []core.TreeNode{}
	}
	return &snapshotTreeOutput{Body: snapshotTreeResponse{
		SnapshotID: snapshotID,
		Path:       snapshotPath,
		Nodes:      nodes,
	}}, nil
}

// --- file download (streaming, chi route) ------------------------------------

// handleDownloadSnapshotFile streams one file out of a snapshot through
// core.Runner.Dump. It is a plain chi handler (not a Huma operation) because the
// response body is a stream, and it is still covered by the admin bearer token
// middleware because it lives under /api/v1.
func (s *Server) handleDownloadSnapshotFile(w http.ResponseWriter, r *http.Request) {
	runner, ok := s.restic.(Maintenance)
	if !ok {
		writeError(w, http.StatusNotImplemented, "not_implemented", "this server does not support file download")
		return
	}
	// chi returns the raw (still escaped) path segment, so unescape before
	// validation: otherwise "..%%2fetc" would slip past the traversal check.
	repoID, err := url.PathUnescape(chi.URLParam(r, "repoID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid repository id")
		return
	}
	snapID, err := url.PathUnescape(chi.URLParam(r, "snapId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid snapshot id")
		return
	}
	repository, password, err := s.repositoryWithPassword(r.Context(), repoID)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	snapshotID, err := validateSnapshotID(snapID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	archive := snapshotArchiveRequested(r)
	rawPath := r.URL.Query().Get("path")
	if archive && strings.TrimSpace(rawPath) == "" {
		// The root directory is a valid archive target; an omitted path means
		// "the whole snapshot" for directory downloads.
		rawPath = "/"
	}
	filePath, err := validateSnapshotPath("path", rawPath, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	filename := sanitizedFilename(filePath)
	contentType := "application/octet-stream"
	opts := core.DumpOptions{SnapshotID: snapshotID, FilePath: filePath}
	if archive {
		filename = archiveFilename(filePath, snapshotID)
		contentType = "application/zip"
		opts.Archive = "zip"
		opts.IsDirectory = true
	}
	select {
	case s.dumpSem <- struct{}{}:
		defer func() { <-s.dumpSem }()
	default:
		writeError(w, http.StatusTooManyRequests, "too_many_requests", "too many concurrent snapshot downloads")
		return
	}

	target, restSecret, err := BuildResticRepository(s.store, repository, password)
	if err != nil {
		writeAPIError(w, apiError(err))
		return
	}
	stream := &snapshotFileWriter{w: w, filename: filename, contentType: contentType}
	dumpErr := runner.Dump(r.Context(), target, opts, stream)

	if dumpErr != nil {
		if !stream.started {
			// Nothing has been sent yet: report a normal restic error.
			writeAPIError(w, apiResticStatusError(http.StatusBadGateway, dumpErr, password, restSecret))
			return
		}
		// The body is already streaming; only the (sanitized) log line remains.
		s.logger.Error("snapshot download failed mid-stream",
			"repo_id", repository.ID, "error", sanitizeSecret(dumpErr.Error(), password, restSecret))
		return
	}
	if !stream.started {
		// Empty file: still emit the headers so the client gets a valid response.
		stream.start()
	}
}

// writeAPIError renders a Huma status error (or an internal one) for the plain
// chi handlers in this file. Messages produced by apiError/apiResticStatusError
// are already sanitized and contain no secrets.
func writeAPIError(w http.ResponseWriter, err error) {
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		status := statusErr.GetStatus()
		writeError(w, status, errorCodeForStatus(status), statusErr.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
}

func errorCodeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict:
		return "conflict"
	case http.StatusUnprocessableEntity:
		return "restic_error"
	case http.StatusNotImplemented:
		return "not_implemented"
	case http.StatusBadGateway:
		return "bad_gateway"
	case http.StatusServiceUnavailable:
		return "shutting_down"
	default:
		return "internal_error"
	}
}

// snapshotFileWriter defers the response headers until the first byte arrives so
// a restic failure (missing snapshot/file) can still produce a clean error
// status instead of a truncated 200.
type snapshotFileWriter struct {
	w           http.ResponseWriter
	filename    string
	contentType string
	started     bool
}

func (fw *snapshotFileWriter) start() {
	contentType := fw.contentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	fw.w.Header().Set("Content-Type", contentType)
	fw.w.Header().Set("X-Content-Type-Options", "nosniff")
	fw.w.Header().Set("Cache-Control", "no-store")
	fw.w.Header().Set("Content-Disposition", "attachment; filename=\""+fw.filename+"\"")
	fw.w.WriteHeader(http.StatusOK)
	fw.started = true
}

func (fw *snapshotFileWriter) Write(p []byte) (int, error) {
	if !fw.started {
		fw.start()
	}
	return fw.w.Write(p)
}

// snapshotArchiveRequested reports whether the caller asked for a directory
// archive. Several query spellings are accepted so clients can use the most
// natural one; single-file downloads keep their historical behaviour.
func snapshotArchiveRequested(r *http.Request) bool {
	if strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/archive") {
		return true
	}
	query := r.URL.Query()
	switch strings.ToLower(strings.TrimSpace(query.Get("archive"))) {
	case "zip", "1", "true":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(query.Get("format"))) {
	case "zip":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(query.Get("type"))) {
	case "dir", "directory", "zip":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(query.Get("dir"))) {
	case "1", "true", "zip":
		return true
	}
	if rawPath := query.Get("path"); rawPath != "" && rawPath != "/" && strings.HasSuffix(rawPath, "/") {
		return true
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/zip")
}

// archiveFilename builds a sanitized `<directory>.zip` attachment name. The
// root directory becomes snapshot-<id>.zip rather than a bare ".zip".
func archiveFilename(filePath, snapshotID string) string {
	base := sanitizedFilename(filePath)
	if strings.TrimSpace(filePath) == "/" || base == "download" {
		base = "snapshot-" + sanitizedFilename(snapshotID)
	}
	return base + ".zip"
}

// sanitizedFilename derives a safe attachment filename from a snapshot path:
// directory separators are dropped, and quotes, control characters and NUL are
// removed so the Content-Disposition header cannot be broken or injected.
func sanitizedFilename(filePath string) string {
	name := path.Base(strings.ReplaceAll(filePath, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r == '/' || r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "download"
	}
	return name
}

// --- restore ----------------------------------------------------------------

type restoreRequest struct {
	SnapshotID string `json:"snapshot_id"`
	Target     string `json:"target" doc:"Absolute destination path"`
}

type restoreInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
	Body   restoreRequest
}

type restoreOutput struct{ Body runResponse }

// startRestore creates the running row and launches the background restore,
// mirroring the backup lifecycle (registerRun + wait group + persisted terminal
// state).
func (s *Server) startRestore(ctx context.Context, in *restoreInput) (*restoreOutput, error) {
	runner, err := s.maintenance()
	if err != nil {
		return nil, err
	}
	repository, password, err := s.repositoryWithPassword(ctx, in.RepoID)
	if err != nil {
		return nil, err
	}
	snapshotID, err := validateSnapshotID(in.Body.SnapshotID)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	target, err := validateLocalPath("target", strings.TrimSpace(in.Body.Target))
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	resticTarget, restSecret, err := BuildResticRepository(s.store, repository, password)
	if err != nil {
		return nil, apiError(err)
	}

	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, huma.Error503ServiceUnavailable("server is shutting down")
	}

	run, err := s.store.CreateRun(ctx, store.CreateRunParams{
		RepoID:    repository.ID,
		Operation: string(core.OperationRestore),
	})
	if err != nil {
		return nil, apiError(err)
	}

	runCtx, cancel := context.WithCancel(s.baseCtx)
	if !s.registerRun(run.ID, cancel) {
		cancel()
		_, _ = s.finishRun(context.Background(), run.ID, store.FinishRunParams{
			Status:   store.RunStatusCanceled,
			ErrorMsg: "server is shutting down",
		})
		return nil, huma.Error503ServiceUnavailable("server is shutting down")
	}
	go s.runRestore(runCtx, cancel, run.ID, repository, password, restSecret, resticTarget, runner, core.RestoreOptions{
		RunID:      run.ID,
		SnapshotID: snapshotID,
		Target:     target,
	})
	s.logger.Info("restore started", "run_id", run.ID, "repo_id", repository.ID, "snapshot_id", snapshotID)
	return &restoreOutput{Body: toRunResponse(run, true)}, nil
}

func (s *Server) runRestore(ctx context.Context, cancel context.CancelFunc, runID string, repository *store.Repository, password, restSecret []byte, target core.Repository, runner Maintenance, opts core.RestoreOptions) {
	defer s.wg.Done()
	defer cancel()
	defer s.unregisterRun(runID)

	result, runErr := s.executeRestore(ctx, runner, runID, target, opts, password, restSecret)
	// Unregister before persisting the terminal status so observers that see a
	// completed row can never still see a stale cancelable=true flag.
	s.unregisterRun(runID)
	logContent := ""
	if result != nil {
		logContent = result.Output
	}
	if logContent == "" && runErr != nil {
		logContent = runErr.Error()
	}
	s.persistRunLog(runID, "", logContent, password, restSecret)
	params := restoreFinishParams(ctx, result, runErr, password, restSecret)
	if _, err := s.finishRun(context.Background(), runID, params); err != nil {
		s.logger.Error("persist run result", "run_id", runID, "error", err)
	}
	s.logger.Log(context.Background(), runOutcomeLevel(params.Status), "restore finished",
		"run_id", runID,
		"repo_id", repository.ID,
		"snapshot_id", opts.SnapshotID,
		"status", string(params.Status),
	)
	s.invalidateSnapshots(repository.ID)
}

func (s *Server) executeRestore(ctx context.Context, runner Maintenance, runID string, target core.Repository, opts core.RestoreOptions, secrets ...[]byte) (result *core.RestoreResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			// A panic can embed a repository secret; sanitize before logging or
			// persisting it.
			detail := sanitizeSecret(fmt.Sprint(recovered), secrets...)
			err = fmt.Errorf("restore runner panicked: %s", detail)
			s.logger.Error("restore runner panicked", "run_id", runID, "panic", detail)
		}
	}()
	opts.RunID = runID
	return runner.Restore(ctx, target, opts)
}

func restoreFinishParams(ctx context.Context, result *core.RestoreResult, runErr error, secrets ...[]byte) store.FinishRunParams {
	if ctx.Err() != nil {
		return store.FinishRunParams{Status: store.RunStatusCanceled, ErrorMsg: "run canceled"}
	}
	params := store.FinishRunParams{Status: store.RunStatusFailed}
	if result != nil {
		params.Status = storeStatus(result.Status)
		if result.ExitCode >= 0 {
			exitCode := result.ExitCode
			params.ExitCode = &exitCode
		}
		params.SnapshotID = result.SnapshotID
		params.Summary = restoreSummary(result, secrets...)
	}
	if runErr != nil {
		params.ErrorMsg = sanitizeSecret(runErr.Error(), secrets...)
	}
	return params
}

func restoreSummary(result *core.RestoreResult, secrets ...[]byte) json.RawMessage {
	doc := map[string]any{}
	if result.Summary != nil {
		doc["restic"] = result.Summary
	}
	if result.SnapshotID != "" {
		doc["snapshot_id"] = result.SnapshotID
	}
	if len(result.Warnings) > 0 {
		doc["warnings"] = result.Warnings
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(sanitizeSecret(string(encoded), secrets...))
}

// --- unlock -----------------------------------------------------------------

type unlockRequest struct {
	RemoveAll bool `json:"remove_all,omitempty" doc:"Remove all locks, including non-stale ones"`
}

type unlockInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
	Body   unlockRequest
}

type unlockResponse struct {
	Status   string `json:"status"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output,omitempty"`
}

type unlockOutput struct{ Body unlockResponse }

func (s *Server) unlockRepository(ctx context.Context, in *unlockInput) (*unlockOutput, error) {
	runner, err := s.maintenance()
	if err != nil {
		return nil, err
	}
	repository, password, err := s.repositoryWithPassword(ctx, in.RepoID)
	if err != nil {
		return nil, err
	}
	target, restSecret, err := BuildResticRepository(s.store, repository, password)
	if err != nil {
		return nil, apiError(err)
	}
	run, err := s.store.CreateRun(ctx, store.CreateRunParams{
		RepoID:    repository.ID,
		Operation: string(core.OperationUnlock),
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.logger.Info("unlock started", "run_id", run.ID, "repo_id", repository.ID, "remove_all", in.Body.RemoveAll)
	result, runErr := s.executeUnlock(ctx, runner, run.ID, target, core.UnlockOptions{
		RunID:     run.ID,
		RemoveAll: in.Body.RemoveAll,
	}, password, restSecret)
	s.invalidateSnapshots(repository.ID)

	params := unlockFinishParams(ctx, result, runErr, password, restSecret)
	logContent := ""
	if result != nil {
		logContent = strings.TrimSpace(result.Output)
	}
	if logContent == "" && params.ErrorMsg != "" {
		logContent = params.ErrorMsg
	}
	if logContent == "" {
		if params.Status == store.RunStatusCompleted || params.Status == store.RunStatusCompletedWithWarnings {
			logContent = "restic unlock completed"
		} else {
			logContent = "restic unlock failed"
		}
	}
	s.persistRunLog(run.ID, "", logContent, password, restSecret)
	if _, finishErr := s.finishRun(context.Background(), run.ID, params); finishErr != nil {
		s.logger.Error("persist run result", "run_id", run.ID, "error", finishErr)
	}
	s.logger.Log(context.Background(), runOutcomeLevel(params.Status), "unlock finished",
		"run_id", run.ID,
		"repo_id", repository.ID,
		"remove_all", in.Body.RemoveAll,
		"status", string(params.Status),
	)

	if runErr != nil {
		return nil, apiResticStatusError(http.StatusBadGateway, runErr, password, restSecret)
	}
	if result == nil {
		return nil, huma.Error502BadGateway("restic unlock returned no result")
	}
	return &unlockOutput{Body: unlockResponse{
		Status:   string(result.Status),
		ExitCode: result.ExitCode,
		Output:   sanitizeSecret(strings.TrimSpace(result.Output), password, restSecret),
	}}, nil
}

func (s *Server) executeUnlock(ctx context.Context, runner Maintenance, runID string, target core.Repository, opts core.UnlockOptions, secrets ...[]byte) (result *core.UnlockResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			detail := sanitizeRepositoryError(fmt.Sprint(recovered), secrets...)
			err = fmt.Errorf("unlock runner panicked: %s", detail)
			if s.logger != nil {
				s.logger.Error("unlock runner panicked", "run_id", runID, "panic", detail)
			}
			result = &core.UnlockResult{CommandResult: core.CommandResult{
				RunID:     runID,
				Operation: core.OperationUnlock,
				Status:    core.StatusFailed,
				ExitCode:  -1,
			}}
		}
	}()
	return runner.Unlock(ctx, target, opts)
}

func unlockFinishParams(ctx context.Context, result *core.UnlockResult, runErr error, secrets ...[]byte) store.FinishRunParams {
	if ctx.Err() != nil {
		return store.FinishRunParams{Status: store.RunStatusCanceled, ErrorMsg: "run canceled"}
	}
	params := store.FinishRunParams{Status: store.RunStatusFailed}
	if result != nil {
		params.Status = storeStatus(result.Status)
		if result.ExitCode >= 0 {
			exitCode := result.ExitCode
			params.ExitCode = &exitCode
		}
	}
	if runErr != nil {
		params.ErrorMsg = sanitizeRepositoryError(runErr.Error(), secrets...)
	} else if result == nil {
		params.ErrorMsg = "restic unlock returned no result"
	}
	return params
}

// registerMaintenanceOperations adds the snapshot browser, restore and unlock
// operations to the Huma contract.
func (s *Server) registerMaintenanceOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listSnapshotTree",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/repos/{repoID}/snapshots/{snapId}/tree",
		Summary:     "List the nodes of a snapshot (restic ls)",
		Tags:        []string{"snapshots"},
	}, s.listSnapshotTree)

	huma.Register(api, huma.Operation{
		OperationID:   "startRestore",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/repos/{repoID}/restore",
		Summary:       "Restore a snapshot asynchronously",
		Tags:          []string{"restore"},
		DefaultStatus: http.StatusAccepted,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.startRestore)

	huma.Register(api, huma.Operation{
		OperationID:  "unlockRepository",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/repos/{repoID}/unlock",
		Summary:      "Remove stale restic locks",
		Tags:         []string{"maintenance"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.unlockRepository)
}

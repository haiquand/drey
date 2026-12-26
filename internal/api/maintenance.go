package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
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

const (
	// EnvRestoreUID configures the optional numeric UID applied recursively to
	// a restored target directory after a successful restore.
	EnvRestoreUID = "DREY_RESTORE_UID"
	// EnvRestoreGID configures the optional numeric GID applied recursively to
	// a restored target directory after a successful restore.
	EnvRestoreGID = "DREY_RESTORE_GID"
)

// ParseRestoreOwnerEnv parses DREY_RESTORE_UID and DREY_RESTORE_GID. Both must
// be unset (disabled) or both must be positive decimal integers (enabled).
// Error messages intentionally omit raw input values so nothing sensitive can
// ever leak into startup logs.
func ParseRestoreOwnerEnv(getenv func(string) string) (*int, *int, error) {
	if getenv == nil {
		return nil, nil, nil
	}
	rawUID := strings.TrimSpace(getenv(EnvRestoreUID))
	rawGID := strings.TrimSpace(getenv(EnvRestoreGID))
	if rawUID == "" && rawGID == "" {
		return nil, nil, nil
	}
	if rawUID == "" || rawGID == "" {
		return nil, nil, fmt.Errorf("%s and %s must both be set when configuring restore ownership", EnvRestoreUID, EnvRestoreGID)
	}
	uid, err := parsePositiveIntEnv(EnvRestoreUID, rawUID)
	if err != nil {
		return nil, nil, err
	}
	gid, err := parsePositiveIntEnv(EnvRestoreGID, rawGID)
	if err != nil {
		return nil, nil, err
	}
	return &uid, &gid, nil
}

func parsePositiveIntEnv(name, raw string) (int, error) {
	if raw == "" {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("%s must be a positive integer", name)
		}
	}
	val, err := strconv.Atoi(raw)
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return val, nil
}

func validateRestoreOwnerConfig(uid, gid *int) (*int, *int, error) {
	if uid == nil && gid == nil {
		return nil, nil, nil
	}
	if uid == nil || gid == nil {
		return nil, nil, fmt.Errorf("%s and %s must both be set when configuring restore ownership", EnvRestoreUID, EnvRestoreGID)
	}
	if *uid <= 0 {
		return nil, nil, fmt.Errorf("%s must be a positive integer", EnvRestoreUID)
	}
	if *gid <= 0 {
		return nil, nil, fmt.Errorf("%s must be a positive integer", EnvRestoreGID)
	}
	u, g := *uid, *gid
	return &u, &g, nil
}

type restoreChownResult struct {
	UID             int    `json:"uid"`
	GID             int    `json:"gid"`
	Chowned         int    `json:"chowned"`
	SkippedSymlinks int    `json:"skipped_symlinks"`
	Failed          int    `json:"failed"`
	FirstError      string `json:"-"`
}

func (r *restoreChownResult) warningMessage() string {
	if r == nil || r.Failed == 0 {
		return ""
	}
	if r.FirstError != "" {
		return fmt.Sprintf("restore ownership update failed for %d item(s) (uid=%d, gid=%d): %s", r.Failed, r.UID, r.GID, r.FirstError)
	}
	return fmt.Sprintf("restore ownership update failed for %d item(s) (uid=%d, gid=%d)", r.Failed, r.UID, r.GID)
}

func (r *restoreChownResult) logLine() string {
	if r == nil {
		return ""
	}
	if r.Failed > 0 {
		return "warning: " + r.warningMessage()
	}
	return fmt.Sprintf("restore ownership updated (uid=%d, gid=%d, chowned=%d, skipped_symlinks=%d)", r.UID, r.GID, r.Chowned, r.SkippedSymlinks)
}

func (s *Server) shouldChownRestore(ctx context.Context, result *core.RestoreResult, runErr error) bool {
	if s.restoreUID == nil || s.restoreGID == nil {
		return false
	}
	if ctx.Err() != nil || runErr != nil || result == nil {
		return false
	}
	status := storeStatus(result.Status)
	return status == store.RunStatusCompleted || status == store.RunStatusCompletedWithWarnings
}

type restoreChownFunc func(root *os.Root, absPath, relName string, uid, gid int) error

func defaultRestoreChown(root *os.Root, _ string, relName string, uid, gid int) error {
	return root.Lchown(relName, uid, gid)
}

func (s *Server) applyRestoreOwnership(ctx context.Context, runID, target string, secrets ...[]byte) restoreChownResult {
	uid, gid := *s.restoreUID, *s.restoreGID
	// s.chownFn is only overridden by tests prior to starting requests and is
	// never mutated concurrently during server operation.
	chownFn := s.chownFn
	if chownFn == nil {
		chownFn = defaultRestoreChown
	}
	res := chownRestoreTarget(ctx, target, uid, gid, chownFn)
	safeTarget := sanitizeSecret(target, secrets...)
	if res.Failed > 0 {
		s.logger.Warn("restore ownership update incomplete",
			"run_id", runID,
			"target", safeTarget,
			"uid", uid,
			"gid", gid,
			"chowned", res.Chowned,
			"skipped_symlinks", res.SkippedSymlinks,
			"failed", res.Failed,
			"error", sanitizeSecret(res.FirstError, secrets...),
		)
	} else {
		s.logger.Info("restore ownership updated",
			"run_id", runID,
			"target", safeTarget,
			"uid", uid,
			"gid", gid,
			"chowned", res.Chowned,
			"skipped_symlinks", res.SkippedSymlinks,
		)
	}
	return res
}

// chownRestoreTarget recursively applies uid/gid to non-symlink entries within
// target using fd-anchored os.Root traversal and a non-following chown
// function (root.Lchown by default). It refuses invalid paths, filesystem
// roots, and symlink or non-directory targets, and checks inode identity with
// os.SameFile across opens so a directory replaced with a symlink mid-walk
// can never escape target.
//
// Symlinks themselves are intentionally skipped (neither followed nor passed
// to Lchown) as a conservative safety trade-off; the skipped count is reported
// in summary.ownership.skipped_symlinks.
func chownRestoreTarget(ctx context.Context, target string, uid, gid int, chownFn restoreChownFunc) restoreChownResult {
	res := restoreChownResult{UID: uid, GID: gid}
	recordErr := func(err error) {
		res.Failed++
		if res.FirstError == "" && err != nil {
			res.FirstError = err.Error()
		}
	}
	if chownFn == nil {
		chownFn = defaultRestoreChown
	}
	cleanTarget, err := validateLocalPath("target", strings.TrimSpace(target))
	if err != nil {
		recordErr(err)
		return res
	}
	if filepath.Dir(cleanTarget) == cleanTarget {
		recordErr(errors.New("refusing to chown filesystem root"))
		return res
	}
	rootInfo, err := os.Lstat(cleanTarget)
	if err != nil {
		recordErr(err)
		return res
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		recordErr(errors.New("refusing to chown symlink restore target"))
		return res
	}
	if !rootInfo.IsDir() {
		recordErr(errors.New("restore target is not a directory"))
		return res
	}
	root, err := os.OpenRoot(cleanTarget)
	if err != nil {
		recordErr(err)
		return res
	}
	defer func() { _ = root.Close() }()
	openedInfo, err := root.Stat(".")
	if err != nil {
		recordErr(err)
		return res
	}
	if !os.SameFile(rootInfo, openedInfo) {
		recordErr(errors.New("restore target changed while opening"))
		return res
	}

	walkRestoreRoot(ctx, root, cleanTarget, uid, gid, chownFn, &res)
	return res
}

func walkRestoreRoot(ctx context.Context, root *os.Root, absDir string, uid, gid int, chownFn restoreChownFunc, res *restoreChownResult) {
	recordErr := func(err error) {
		res.Failed++
		if res.FirstError == "" && err != nil {
			res.FirstError = err.Error()
		}
	}
	if ctx != nil {
		if cerr := ctx.Err(); cerr != nil {
			recordErr(cerr)
			return
		}
	}
	if err := chownFn(root, absDir, ".", uid, gid); err != nil {
		recordErr(err)
	} else {
		res.Chowned++
	}

	dirFile, err := root.Open(".")
	if err != nil {
		recordErr(err)
		return
	}
	entries, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		recordErr(readErr)
	}
	for _, entry := range entries {
		if ctx != nil {
			if cerr := ctx.Err(); cerr != nil {
				recordErr(cerr)
				return
			}
		}
		name := entry.Name()
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			recordErr(errors.New("invalid directory entry name"))
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			res.SkippedSymlinks++
			continue
		}
		info, lerr := root.Lstat(name)
		if lerr != nil {
			recordErr(lerr)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			res.SkippedSymlinks++
			continue
		}
		if info.IsDir() {
			subRoot, openErr := root.OpenRoot(name)
			if openErr != nil {
				if curInfo, cerr := root.Lstat(name); cerr == nil && curInfo.Mode()&os.ModeSymlink != 0 {
					res.SkippedSymlinks++
					continue
				}
				recordErr(openErr)
				continue
			}
			subInfo, statErr := subRoot.Stat(".")
			if statErr != nil {
				_ = subRoot.Close()
				recordErr(statErr)
				continue
			}
			if !os.SameFile(info, subInfo) {
				_ = subRoot.Close()
				if curInfo, cerr := root.Lstat(name); cerr == nil && curInfo.Mode()&os.ModeSymlink != 0 {
					res.SkippedSymlinks++
				} else {
					recordErr(errors.New("directory changed during restore ownership traversal"))
				}
				continue
			}
			walkRestoreRoot(ctx, subRoot, filepath.Join(absDir, name), uid, gid, chownFn, res)
			_ = subRoot.Close()
			continue
		}
		if err := chownFn(root, filepath.Join(absDir, name), name, uid, gid); err != nil {
			recordErr(err)
			continue
		}
		res.Chowned++
	}
}

func applyRestoreChownToFinishParams(params *store.FinishRunParams, chownResult *restoreChownResult, secrets ...[]byte) {
	if params == nil || chownResult == nil || params.Status == store.RunStatusCanceled {
		return
	}
	doc := map[string]any{}
	if len(params.Summary) > 0 {
		_ = json.Unmarshal(params.Summary, &doc)
	}
	doc["ownership"] = chownResult
	if chownResult.Failed > 0 {
		if params.Status == store.RunStatusCompleted {
			params.Status = store.RunStatusCompletedWithWarnings
		}
		warnMsg := sanitizeSecret(chownResult.warningMessage(), secrets...)
		warnings := extractStringSlice(doc["warnings"])
		warnings = append(warnings, warnMsg)
		doc["warnings"] = warnings
	}
	encoded, err := json.Marshal(doc)
	if err == nil {
		params.Summary = json.RawMessage(sanitizeSecret(string(encoded), secrets...))
	}
}

func extractStringSlice(raw any) []string {
	switch typed := raw.(type) {
	case []string:
		return append([]string(nil), typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func (s *Server) runRestore(ctx context.Context, cancel context.CancelFunc, runID string, repository *store.Repository, password, restSecret []byte, target core.Repository, runner Maintenance, opts core.RestoreOptions) {
	defer s.wg.Done()
	defer cancel()
	defer s.unregisterRun(runID)

	result, runErr := s.executeRestore(ctx, runner, runID, target, opts, password, restSecret)
	var chownResult *restoreChownResult
	if s.shouldChownRestore(ctx, result, runErr) {
		res := s.applyRestoreOwnership(ctx, runID, opts.Target, password, restSecret)
		chownResult = &res
	}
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
	params := restoreFinishParams(ctx, result, runErr, password, restSecret)
	if chownResult != nil && params.Status != store.RunStatusCanceled {
		if line := chownResult.logLine(); line != "" {
			if logContent != "" && !strings.HasSuffix(logContent, "\n") {
				logContent += "\n"
			}
			logContent += line
		}
		applyRestoreChownToFinishParams(&params, chownResult, password, restSecret)
	}
	s.persistRunLog(runID, "", logContent, password, restSecret)
	// Invalidate snapshots before persisting the terminal status so observers
	// that see the completed run cannot read a stale cached snapshot list.
	s.invalidateSnapshots(repository.ID)
	if _, err := s.finishRun(context.Background(), runID, params); err != nil {
		s.logger.Error("persist run result", "run_id", runID, "error", err)
	}
	s.logger.Log(context.Background(), runOutcomeLevel(params.Status), "restore finished",
		"run_id", runID,
		"repo_id", repository.ID,
		"snapshot_id", opts.SnapshotID,
		"status", string(params.Status),
	)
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

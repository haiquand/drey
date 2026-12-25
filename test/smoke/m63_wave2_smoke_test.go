//go:build smoke

package smoke

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The types below mirror the M6.3 public API contract locally so the smoke
// suite remains a black-box test that never imports internal packages.
type m63Repository struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Type            string     `json:"type"`
	Location        string     `json:"location"`
	Password        string     `json:"password"`
	RestAuthEnabled bool       `json:"rest_auth_enabled,omitempty"`
	RestUsername    string     `json:"rest_username,omitempty"`
	LastStatus      string     `json:"last_status"`
	LastError       string     `json:"last_error"`
	LastCheckedAt   *time.Time `json:"last_checked_at"`
}

type m63Token struct {
	ID          string     `json:"id"`
	RepoID      string     `json:"repo_id"`
	Name        string     `json:"name"`
	Prefix      string     `json:"prefix"`
	Fingerprint string     `json:"fingerprint"`
	Masked      string     `json:"masked"`
	AppendOnly  bool       `json:"append_only"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	Token       string     `json:"token"`
}

type m63TokenList struct {
	Tokens []m63Token `json:"tokens"`
}

type m63SnapshotItem struct {
	ID               string    `json:"id"`
	ShortID          string    `json:"short_id"`
	RepoID           string    `json:"repo_id"`
	RepoName         string    `json:"repo_name"`
	BackupID         string    `json:"backup_id"`
	BackupName       string    `json:"backup_name"`
	SourceName       string    `json:"source_name"`
	RetentionSummary string    `json:"retention_summary"`
	RunID            string    `json:"run_id"`
	Origin           string    `json:"origin"`
	Tags             []string  `json:"tags"`
	Time             time.Time `json:"time"`
}

type m63OfflineRepo struct {
	RepoID   string `json:"repo_id"`
	RepoName string `json:"repo_name"`
	Error    string `json:"error"`
}

type m63AllSnapshotsResponse struct {
	Items        []m63SnapshotItem `json:"items"`
	Total        int               `json:"total"`
	Page         int               `json:"page"`
	Limit        int               `json:"limit"`
	OfflineRepos []m63OfflineRepo  `json:"offline_repos"`
}

type m63RunLog struct {
	RunID     string `json:"run_id"`
	Content   string `json:"content"`
	SizeBytes int    `json:"size_bytes"`
	Available bool   `json:"available"`
}

type m63AuditList struct {
	Audits []struct {
		Action       string         `json:"action"`
		ResourceType string         `json:"resource_type"`
		ResourceID   string         `json:"resource_id"`
		Detail       map[string]any `json:"detail"`
	} `json:"audits"`
}

type m63SourceDetail struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Paths        []string `json:"paths"`
	MissingPaths []string `json:"missing_paths,omitempty"`
}

func m63CreateLocalRepo(t *testing.T, server *serverProcess, name, location, password string) m63Repository {
	t.Helper()
	res := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     name,
		"type":     "local",
		"location": location,
		"origin":   "init",
		"password": password,
	})
	requireStatus(t, res, http.StatusCreated)
	var repo m63Repository
	res.decode(t, &repo)
	requireID(t, "repository", repo.ID)
	if repo.Name != name || repo.Type != "local" || repo.Location != location {
		t.Fatalf("created repository = id=%q name=%q type=%q location=%q, want name %q type local location %q",
			repo.ID, repo.Name, repo.Type, repo.Location, name, location)
	}
	return repo
}

func m63CreateSource(t *testing.T, server *serverProcess, name string, paths []string) source {
	t.Helper()
	res := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
		"name":  name,
		"paths": paths,
	})
	requireStatus(t, res, http.StatusCreated)
	var src source
	res.decode(t, &src)
	requireID(t, "source", src.ID)
	if src.Name != name {
		t.Fatalf("created source name = %q, want %q", src.Name, name)
	}
	return src
}

func m63CreateBackup(t *testing.T, server *serverProcess, name, repoID string, sourceID *string, retention map[string]any, tags []string) backup {
	t.Helper()
	payload := map[string]any{
		"name":    name,
		"repo_id": repoID,
		"tags":    tags,
	}
	if sourceID != nil {
		payload["source_id"] = *sourceID
	}
	if retention != nil {
		payload["retention"] = retention
	}
	res := server.api(t, http.MethodPost, "/api/v1/backups", payload)
	requireStatus(t, res, http.StatusCreated)
	var result backup
	res.decode(t, &result)
	requireID(t, "backup", result.ID)
	if result.Name != name {
		t.Fatalf("created backup name = %q, want %q", result.Name, name)
	}
	return result
}

func m63RESTRepoURL(server *serverProcess, repoName string) string {
	return "rest:" + server.baseURL + "/rest/" + repoName
}

func m63RESTEnv(t *testing.T, password, token string) []string {
	t.Helper()
	return append(resticPasswordEnv(t, password),
		"RESTIC_REST_USERNAME=drey",
		"RESTIC_REST_PASSWORD="+token,
	)
}

func m63ResticBackupExternal(t *testing.T, server *serverProcess, repoName, password, token, sourceDir string, tags ...string) {
	t.Helper()
	args := []string{"backup"}
	for _, tag := range tags {
		args = append(args, "--tag", tag)
	}
	args = append(args, sourceDir)
	out, err := runResticCLI(t, server.resticBin, m63RESTRepoURL(server, repoName),
		m63RESTEnv(t, password, token), args...)
	if err != nil {
		out = strings.ReplaceAll(out, token, "***")
		out = strings.ReplaceAll(out, password, "***")
		t.Fatalf("external restic backup through /rest/ failed: %v\n%s", err, out)
	}
}

func m63RestRequest(t *testing.T, server *serverProcess, method, path, token string, body []byte) *httpResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, server.baseURL+path, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	req.SetBasicAuth("drey", token)
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := server.anonClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	buffered, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s response: %v", method, path, err)
	}
	return &httpResult{
		Method: method,
		Path:   path,
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		Body:   buffered,
	}
}

func m63PutRESTBlob(t *testing.T, server *serverProcess, repoName, objectType string, payload []byte, token string) string {
	t.Helper()
	sum := sha256.Sum256(payload)
	id := hex.EncodeToString(sum[:])
	path := "/rest/" + url.PathEscape(repoName) + "/" + objectType + "/" + id
	res := m63RestRequest(t, server, http.MethodPost, path, token, payload)
	requireStatus(t, res, http.StatusOK)
	return id
}

func m63ResticSnapshotIDs(t *testing.T, resticBin, repoLocation string, env []string) []string {
	t.Helper()
	out := strings.TrimSpace(runRestic(t, resticBin, repoLocation, env, "snapshots", "--json"))
	if out == "" {
		return nil
	}
	var rows []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("parse restic snapshots JSON: %v", err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func m63ContainsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func m63RequireNoSecret(t *testing.T, res *httpResult, secret, what string) {
	t.Helper()
	if secret != "" && bytes.Contains(res.Body, []byte(secret)) {
		t.Fatalf("%s %s response leaked %s", res.Method, res.Path, what)
	}
}

func m63RequireNoSecrets(t *testing.T, res *httpResult, context string, secrets ...string) {
	t.Helper()
	for i, secret := range secrets {
		if secret != "" && bytes.Contains(res.Body, []byte(secret)) {
			t.Fatalf("%s %s response leaked secret #%d in %s", res.Method, res.Path, i+1, context)
		}
	}
}

// m63RequireStatusNoBody checks a response status without ever printing the
// response body, for endpoints whose payload may carry one-time secrets.
func m63RequireStatusNoBody(t *testing.T, res *httpResult, want int) {
	t.Helper()
	if res.Status != want {
		t.Fatalf("%s %s status = %d, want %d", res.Method, res.Path, res.Status, want)
	}
}

func m63TokenSummary(tok m63Token) string {
	return fmt.Sprintf("{id=%s repo_id=%s name=%s prefix_set=%v prefix_len=%d masked_set=%v masked_bullets=%v append_only=%v fingerprint_set=%v token_len=%d last_used_set=%v}",
		tok.ID, tok.RepoID, tok.Name, tok.Prefix != "", len(tok.Prefix), tok.Masked != "",
		strings.Contains(tok.Masked, "••••"), tok.AppendOnly,
		tok.Fingerprint != "", len(tok.Token), tok.LastUsedAt != nil)
}

func m63TokenListSummary(tokens []m63Token) string {
	parts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		parts = append(parts, m63TokenSummary(tok))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func m63DecodeTokenResponse(t *testing.T, res *httpResult) m63Token {
	t.Helper()
	var tok m63Token
	if err := json.Unmarshal(res.Body, &tok); err != nil {
		t.Fatalf("%s %s token response is not valid JSON: %v", res.Method, res.Path, err)
	}
	return tok
}

func m63DecodeTokenList(t *testing.T, res *httpResult) m63TokenList {
	t.Helper()
	var list m63TokenList
	if err := json.Unmarshal(res.Body, &list); err != nil {
		t.Fatalf("%s %s token list response is not valid JSON: %v", res.Method, res.Path, err)
	}
	return list
}

func m63ErrorDetail(t *testing.T, res *httpResult) string {
	t.Helper()
	var body struct {
		Detail  string `json:"detail"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(res.Body, &body); err == nil {
		if body.Detail != "" {
			return body.Detail
		}
		if body.Message != "" {
			return body.Message
		}
	}
	return string(res.Body)
}

func TestM63RESTAppendOnlyAndSnapshotCacheInvalidationSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)
	const repoPassword = "m63-rest-repository-password-2026"

	repoDir := filepath.Join(t.TempDir(), "m63-rest-repo")
	repo := m63CreateLocalRepo(t, server, "m63-rest-repo", repoDir, repoPassword)

	// Explicit append_only:false is ignored: repository tokens are always
	// append-only and use the drey_rp_ scheme with the masked display format.
	tokenRes := server.api(t, http.MethodPost, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/tokens", map[string]any{
		"name":        "m63-external-cli",
		"append_only": false,
	})
	m63RequireStatusNoBody(t, tokenRes, http.StatusCreated)
	m63RequireNoSecret(t, tokenRes, repoPassword, "repository password")
	createdToken := m63DecodeTokenResponse(t, tokenRes)
	requireID(t, "repo token", createdToken.ID)
	if !strings.HasPrefix(createdToken.Token, "drey_rp_") {
		t.Fatalf("created token has invalid scheme: %s", m63TokenSummary(createdToken))
	}
	if !createdToken.AppendOnly {
		t.Fatal("created token append_only = false, want true even when request supplies false")
	}
	randomPart := strings.TrimPrefix(createdToken.Token, "drey_rp_")
	if len(randomPart) < 4 {
		t.Fatalf("created token is too short for masked format: %s", m63TokenSummary(createdToken))
	}
	wantMasked := "drey_rp_••••" + randomPart[:4]
	if createdToken.Masked != wantMasked {
		t.Fatalf("created token masked format mismatch: has_expected_prefix=%v masked_len=%d want_len=%d",
			strings.HasPrefix(createdToken.Masked, "drey_rp_••••"), len(createdToken.Masked), len(wantMasked))
	}
	if createdToken.Prefix == "" || createdToken.Fingerprint == "" {
		t.Fatalf("created token metadata incomplete: %s", m63TokenSummary(createdToken))
	}

	listTokens := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/tokens", nil)
	m63RequireStatusNoBody(t, listTokens, http.StatusOK)
	if bytes.Contains(listTokens.Body, []byte(createdToken.Token)) {
		t.Fatal("token list leaked the plaintext repository token")
	}
	tokens := m63DecodeTokenList(t, listTokens)
	if len(tokens.Tokens) != 1 || tokens.Tokens[0].Token != "" || tokens.Tokens[0].Masked != wantMasked || !tokens.Tokens[0].AppendOnly {
		t.Fatalf("listed tokens = %s, want one masked append-only token without plaintext", m63TokenListSummary(tokens.Tokens))
	}

	// Prime both snapshot-list paths (they share the per-repository cache).
	primeRepo := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/snapshots", nil)
	requireStatus(t, primeRepo, http.StatusOK)
	var primeRepoBody snapshotList
	primeRepo.decode(t, &primeRepoBody)
	if primeRepoBody.Count != 0 || len(primeRepoBody.Snapshots) != 0 {
		t.Fatalf("primed repository snapshots = %+v, want empty", primeRepoBody)
	}
	primeAll := server.api(t, http.MethodGet, "/api/v1/snapshots", nil)
	requireStatus(t, primeAll, http.StatusOK)
	var primeAllBody m63AllSnapshotsResponse
	primeAll.decode(t, &primeAllBody)
	if primeAllBody.Total != 0 || len(primeAllBody.Items) != 0 {
		t.Fatalf("primed cross-repo snapshots = %+v, want empty", primeAllBody)
	}

	// A real external restic CLI backup through /rest/ must invalidate the
	// snapshot cache immediately (well within the cache TTL).
	sourceDir := filepath.Join(t.TempDir(), "m63-rest-source")
	writeFile(t, filepath.Join(sourceDir, "external.txt"), "external rest snapshot payload\n")
	m63ResticBackupExternal(t, server, repo.Name, repoPassword, createdToken.Token, sourceDir, "m63-external")

	repoSnapsRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/snapshots", nil)
	requireStatus(t, repoSnapsRes, http.StatusOK)
	var repoSnaps snapshotList
	repoSnapsRes.decode(t, &repoSnaps)
	if repoSnaps.Count != 1 || len(repoSnaps.Snapshots) != 1 {
		t.Fatalf("repository snapshots after external REST backup = %+v, want 1", repoSnaps)
	}
	snapshotID := repoSnaps.Snapshots[0].ID
	requireID(t, "external snapshot", snapshotID)

	allRes := server.api(t, http.MethodGet, "/api/v1/snapshots", nil)
	requireStatus(t, allRes, http.StatusOK)
	var allBody m63AllSnapshotsResponse
	allRes.decode(t, &allBody)
	if allBody.Total != 1 || len(allBody.Items) != 1 {
		t.Fatalf("cross-repo snapshots after external REST backup = %+v, want 1", allBody)
	}
	item := allBody.Items[0]
	if item.ID != snapshotID || item.Origin != "external" || item.RepoID != repo.ID ||
		item.BackupID != "" || item.BackupName != "" || item.SourceName != "" ||
		item.RetentionSummary != "" || item.RunID != "" || item.Tags == nil {
		t.Fatalf("external snapshot item = %+v", item)
	}

	// Global append-only enforcement: DELETE snapshots/data/config is 403 even
	// for a token created with append_only:false, while locks are deletable.
	repoBase := "/rest/" + url.PathEscape(repo.Name)
	delSnapshot := m63RestRequest(t, server, http.MethodDelete, repoBase+"/snapshots/"+snapshotID, createdToken.Token, nil)
	requireStatus(t, delSnapshot, http.StatusForbidden)

	dataID := m63PutRESTBlob(t, server, repo.Name, "data", []byte("m63-append-only-data-blob"), createdToken.Token)
	delData := m63RestRequest(t, server, http.MethodDelete, repoBase+"/data/"+dataID, createdToken.Token, nil)
	requireStatus(t, delData, http.StatusForbidden)

	delConfig := m63RestRequest(t, server, http.MethodDelete, repoBase+"/config", createdToken.Token, nil)
	requireStatus(t, delConfig, http.StatusForbidden)
	getConfig := m63RestRequest(t, server, http.MethodGet, repoBase+"/config", createdToken.Token, nil)
	requireStatus(t, getConfig, http.StatusOK)
	if len(getConfig.Body) == 0 {
		t.Fatal("DELETE /rest/<repo>/config was refused but config content is now empty")
	}

	lockPayload := []byte(fmt.Sprintf(`{"time":%q,"exclusive":false,"hostname":"drey-smoke","username":"drey","pid":1,"uid":0,"gid":0}`,
		"2020-01-01T00:00:00.000000000Z"))
	lockID := m63PutRESTBlob(t, server, repo.Name, "locks", lockPayload, createdToken.Token)
	delLock := m63RestRequest(t, server, http.MethodDelete, repoBase+"/locks/"+lockID, createdToken.Token, nil)
	requireStatus(t, delLock, http.StatusOK)
	getLock := m63RestRequest(t, server, http.MethodGet, repoBase+"/locks/"+lockID, createdToken.Token, nil)
	requireStatus(t, getLock, http.StatusNotFound)

	// The rejected snapshot DELETE must not have removed any snapshot.
	ids := m63ResticSnapshotIDs(t, resticBin, repoDir, resticPasswordEnv(t, repoPassword))
	if !m63ContainsString(ids, snapshotID) {
		t.Fatalf("snapshot %s missing after rejected DELETE: got %v", snapshotID, ids)
	}

	// Successful /rest/ authentication asynchronously records last_used_at.
	deadline := time.Now().Add(asyncTimeout)
	var usedToken m63Token
	for {
		poll := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/tokens", nil)
		m63RequireStatusNoBody(t, poll, http.StatusOK)
		if bytes.Contains(poll.Body, []byte(createdToken.Token)) {
			t.Fatal("token list leaked plaintext token while polling last_used_at")
		}
		polled := m63DecodeTokenList(t, poll)
		for _, tok := range polled.Tokens {
			if tok.ID == createdToken.ID {
				usedToken = tok
			}
		}
		if usedToken.LastUsedAt != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("token %s last_used_at was not set within %s", createdToken.ID, asyncTimeout)
		}
		time.Sleep(pollInterval)
	}

	logs := server.logs.String()
	if strings.Contains(logs, repoPassword) {
		t.Fatal("server logs leaked repository password")
	}
	if strings.Contains(logs, createdToken.Token) {
		t.Fatal("server logs leaked repository token")
	}
}

func TestM63CrossRepoSnapshotsAndOfflineIsolationSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)
	const (
		passwordA = "m63-aggregate-repo-a-password-2026"
		passwordB = "m63-aggregate-repo-b-password-2026"
		passwordC = "m63-aggregate-repo-c-password-2026"
	)

	repoA := m63CreateLocalRepo(t, server, "m63-agg-a", filepath.Join(t.TempDir(), "repo-a"), passwordA)
	repoB := m63CreateLocalRepo(t, server, "m63-agg-b", filepath.Join(t.TempDir(), "repo-b"), passwordB)

	// Repository A: Drey-driven backup with linked backup/run metadata.
	sourceDirA := filepath.Join(t.TempDir(), "source-a")
	writeFile(t, filepath.Join(sourceDirA, "drey.txt"), "drey backup payload\n")
	sourceA := m63CreateSource(t, server, "m63-agg-source-a", []string{sourceDirA})
	backupA := m63CreateBackup(t, server, "m63-agg-backup-a", repoA.ID, &sourceA.ID,
		map[string]any{"keep_last": 3, "keep_daily": 7}, []string{"m63-drey"})
	runA := startBackup(t, server, backupA.ID)
	completedA := waitForRunTerminal(t, server, runA.ID)
	requireCompletedRun(t, completedA)
	requireID(t, "Drey snapshot", completedA.SnapshotID)

	// Repository B: external restic CLI snapshot through /rest/.
	tokenBRes := server.api(t, http.MethodPost, "/api/v1/repos/"+url.PathEscape(repoB.ID)+"/tokens", map[string]any{
		"name": "m63-agg-external",
	})
	m63RequireStatusNoBody(t, tokenBRes, http.StatusCreated)
	tokenB := m63DecodeTokenResponse(t, tokenBRes)
	sourceDirB := filepath.Join(t.TempDir(), "source-b")
	writeFile(t, filepath.Join(sourceDirB, "external.txt"), "external aggregate payload\n")
	m63ResticBackupExternal(t, server, repoB.Name, passwordB, tokenB.Token, sourceDirB, "m63-external-tag")

	repoBSnapsRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repoB.ID)+"/snapshots", nil)
	requireStatus(t, repoBSnapsRes, http.StatusOK)
	var repoBSnaps snapshotList
	repoBSnapsRes.decode(t, &repoBSnaps)
	if repoBSnaps.Count != 1 || len(repoBSnaps.Snapshots) != 1 {
		t.Fatalf("repository B snapshots = %+v, want 1 external snapshot", repoBSnaps)
	}
	externalSnapshotID := repoBSnaps.Snapshots[0].ID
	requireID(t, "external snapshot", externalSnapshotID)

	allRes := server.api(t, http.MethodGet, "/api/v1/snapshots", nil)
	requireStatus(t, allRes, http.StatusOK)
	var all m63AllSnapshotsResponse
	allRes.decode(t, &all)
	if all.Total != 2 || len(all.Items) != 2 || all.Page != 1 || all.Limit != 20 || len(all.OfflineRepos) != 0 {
		t.Fatalf("cross-repo snapshots = %+v, want 2 items on page 1 limit 20", all)
	}
	var itemA, itemB *m63SnapshotItem
	for i := range all.Items {
		item := &all.Items[i]
		if item.Tags == nil {
			t.Fatalf("snapshot item %s has nil tags", item.ID)
		}
		switch item.ID {
		case completedA.SnapshotID:
			itemA = item
		case externalSnapshotID:
			itemB = item
		}
	}
	if itemA == nil || itemB == nil {
		t.Fatalf("cross-repo snapshots missing expected items: %+v", all.Items)
	}
	if itemA.Origin != "drey" || itemA.RepoID != repoA.ID || itemA.RepoName != repoA.Name ||
		itemA.BackupID != backupA.ID || itemA.BackupName != backupA.Name ||
		itemA.SourceName != sourceA.Name || itemA.RetentionSummary != "last 3 · 7d" ||
		itemA.RunID != runA.ID || itemA.Time.IsZero() {
		t.Fatalf("Drey snapshot item = %+v", itemA)
	}
	if itemB.Origin != "external" || itemB.RepoID != repoB.ID || itemB.RepoName != repoB.Name ||
		itemB.BackupID != "" || itemB.BackupName != "" || itemB.SourceName != "" ||
		itemB.RetentionSummary != "" || itemB.RunID != "" || itemB.Time.IsZero() ||
		!m63ContainsString(itemB.Tags, "m63-external-tag") {
		t.Fatalf("external snapshot item = %+v", itemB)
	}

	// repo_id filters isolate a single repository.
	for _, tc := range []struct {
		repoID string
		wantID string
	}{
		{repoA.ID, completedA.SnapshotID},
		{repoB.ID, externalSnapshotID},
	} {
		res := server.api(t, http.MethodGet, "/api/v1/snapshots?repo_id="+url.QueryEscape(tc.repoID), nil)
		requireStatus(t, res, http.StatusOK)
		var body m63AllSnapshotsResponse
		res.decode(t, &body)
		if body.Total != 1 || len(body.Items) != 1 || body.Items[0].ID != tc.wantID || body.Items[0].RepoID != tc.repoID {
			t.Fatalf("repo_id=%s snapshots = %+v", tc.repoID, body)
		}
	}

	// backup_id filter returns only snapshots linked to that backup/run.
	byBackup := server.api(t, http.MethodGet, "/api/v1/snapshots?backup_id="+url.QueryEscape(backupA.ID), nil)
	requireStatus(t, byBackup, http.StatusOK)
	var byBackupBody m63AllSnapshotsResponse
	byBackup.decode(t, &byBackupBody)
	if byBackupBody.Total != 1 || len(byBackupBody.Items) != 1 || byBackupBody.Items[0].ID != completedA.SnapshotID {
		t.Fatalf("backup_id=%s snapshots = %+v", backupA.ID, byBackupBody)
	}

	// #15: renaming sourceA or switching backupA to a different source must not
	// rewrite the historical snapshot's pinned source_name.
	altSourceDir := filepath.Join(t.TempDir(), "source-alt")
	writeFile(t, filepath.Join(altSourceDir, "alt.txt"), "alt source payload\n")
	altSource := m63CreateSource(t, server, "m63-agg-source-alt", []string{altSourceDir})
	renameSourceRes := server.api(t, http.MethodPut, "/api/v1/sources/"+url.PathEscape(sourceA.ID), map[string]any{
		"name":  "m63-agg-source-a-renamed",
		"paths": []string{sourceDirA},
	})
	requireStatus(t, renameSourceRes, http.StatusOK)
	switchBackupRes := server.api(t, http.MethodPatch, "/api/v1/backups/"+url.PathEscape(backupA.ID), map[string]any{
		"source_id": altSource.ID,
	})
	requireStatus(t, switchBackupRes, http.StatusOK)

	pinnedRes := server.api(t, http.MethodGet, "/api/v1/snapshots?backup_id="+url.QueryEscape(backupA.ID), nil)
	requireStatus(t, pinnedRes, http.StatusOK)
	var pinnedBody m63AllSnapshotsResponse
	pinnedRes.decode(t, &pinnedBody)
	if pinnedBody.Total != 1 || len(pinnedBody.Items) != 1 || pinnedBody.Items[0].SourceName != sourceA.Name {
		t.Fatalf("historical snapshot source_name mutated after rename/rebind: %+v, want %q", pinnedBody, sourceA.Name)
	}
	// Restore original source name/binding so downstream assertions see clean state.
	requireStatus(t, server.api(t, http.MethodPut, "/api/v1/sources/"+url.PathEscape(sourceA.ID), map[string]any{
		"name":  sourceA.Name,
		"paths": []string{sourceDirA},
	}), http.StatusOK)
	requireStatus(t, server.api(t, http.MethodPatch, "/api/v1/backups/"+url.PathEscape(backupA.ID), map[string]any{
		"source_id": sourceA.ID,
	}), http.StatusOK)

	// Pagination keeps a stable total and never duplicates an item.
	page1Res := server.api(t, http.MethodGet, "/api/v1/snapshots?page=1&limit=1", nil)
	requireStatus(t, page1Res, http.StatusOK)
	var page1 m63AllSnapshotsResponse
	page1Res.decode(t, &page1)
	page2Res := server.api(t, http.MethodGet, "/api/v1/snapshots?page=2&limit=1", nil)
	requireStatus(t, page2Res, http.StatusOK)
	var page2 m63AllSnapshotsResponse
	page2Res.decode(t, &page2)
	if page1.Total != 2 || page1.Page != 1 || page1.Limit != 1 || len(page1.Items) != 1 ||
		page2.Total != 2 || page2.Page != 2 || page2.Limit != 1 || len(page2.Items) != 1 ||
		page1.Items[0].ID == page2.Items[0].ID {
		t.Fatalf("pagination = page1 %+v page2 %+v, want two distinct pages of one item", page1, page2)
	}

	// A single offline repository is isolated: it never breaks the aggregate
	// listing and its failure is reported sanitized in offline_repos.
	offlineDir := filepath.Join(t.TempDir(), "repo-offline")
	repoC := m63CreateLocalRepo(t, server, "m63-agg-offline-c", offlineDir, passwordC)
	movedDir := offlineDir + ".moved"
	if err := os.Rename(offlineDir, movedDir); err != nil {
		t.Fatalf("move offline repository directory: %v", err)
	}
	restored := false
	defer func() {
		if !restored {
			_ = os.Rename(movedDir, offlineDir)
		}
	}()

	offlineRes := server.api(t, http.MethodGet, "/api/v1/snapshots", nil)
	requireStatus(t, offlineRes, http.StatusOK)
	if bytes.Contains(offlineRes.Body, []byte(passwordC)) {
		t.Fatal("offline aggregate response leaked the offline repository password")
	}
	var offlineBody m63AllSnapshotsResponse
	offlineRes.decode(t, &offlineBody)
	if offlineBody.Total != 2 || len(offlineBody.Items) != 2 || len(offlineBody.OfflineRepos) != 1 {
		t.Fatalf("offline aggregate = %+v, want 2 healthy items and 1 offline repo", offlineBody)
	}
	offlineEntry := offlineBody.OfflineRepos[0]
	if offlineEntry.RepoID != repoC.ID || offlineEntry.RepoName != repoC.Name ||
		strings.TrimSpace(offlineEntry.Error) == "" || strings.Contains(offlineEntry.Error, passwordC) {
		t.Fatalf("offline repo entry = %+v, want sanitized error for repository C", offlineEntry)
	}

	offlineRepoRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repoC.ID)+"/snapshots", nil)
	requireStatus(t, offlineRepoRes, http.StatusBadGateway)
	if bytes.Contains(offlineRepoRes.Body, []byte(passwordC)) {
		t.Fatal("offline repository snapshots response leaked the repository password")
	}

	if err := os.Rename(movedDir, offlineDir); err != nil {
		t.Fatalf("restore offline repository directory: %v", err)
	}
	restored = true
}

func TestM63RepositoryCheckSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)
	const repoPassword = "m63-check-repository-password-2026"

	repoDir := filepath.Join(t.TempDir(), "m63-check-repo")
	repo := m63CreateLocalRepo(t, server, "m63-check-repo", repoDir, repoPassword)

	sourceDir := filepath.Join(t.TempDir(), "m63-check-source")
	writeFile(t, filepath.Join(sourceDir, "payload.txt"), "checkable payload\n")
	src := m63CreateSource(t, server, "m63-check-source", []string{sourceDir})
	b := m63CreateBackup(t, server, "m63-check-backup", repo.ID, &src.ID, nil, nil)
	backupRun := startBackup(t, server, b.ID)
	requireCompletedRun(t, waitForRunTerminal(t, server, backupRun.ID))

	checkRepoPath := "/api/v1/repos/" + url.PathEscape(repo.ID) + "/check"
	checkRunIDs := make([]string, 0, 2)
	for _, payload := range []any{nil, map[string]any{}} {
		checkRes := server.api(t, http.MethodPost, checkRepoPath, payload)
		requireStatus(t, checkRes, http.StatusOK)
		m63RequireNoSecret(t, checkRes, repoPassword, "repository password")
		var checked run
		checkRes.decode(t, &checked)
		requireID(t, "check run", checked.ID)
		requireCompletedRun(t, checked)
		if checked.Operation != "check" || checked.RepoID != repo.ID {
			t.Fatalf("check run = id=%q operation=%q repo_id=%q status=%q, want operation check for repo %s",
				checked.ID, checked.Operation, checked.RepoID, checked.Status, repo.ID)
		}
		checkRunIDs = append(checkRunIDs, checked.ID)
	}

	// The default subset is 10%, recorded in the repo.check audit detail.
	auditRes := server.api(t, http.MethodGet,
		"/api/v1/audits?resource_type=repository&resource_id="+url.QueryEscape(repo.ID)+"&action=repo.check", nil)
	requireStatus(t, auditRes, http.StatusOK)
	var audits m63AuditList
	auditRes.decode(t, &audits)
	if len(audits.Audits) < 2 {
		t.Fatalf("repo.check audits = %+v, want at least 2", audits.Audits)
	}
	for _, audit := range audits.Audits {
		if audit.ResourceID != repo.ID || audit.Detail["subset"] != "10%" {
			t.Fatalf("repo.check audit = %+v, want subset 10%% for repo %s", audit, repo.ID)
		}
	}

	logRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(checkRunIDs[0])+"/log", nil)
	requireStatus(t, logRes, http.StatusOK)
	m63RequireNoSecret(t, logRes, repoPassword, "repository password")
	var checkLog m63RunLog
	logRes.decode(t, &checkLog)
	if !checkLog.Available || strings.TrimSpace(checkLog.Content) == "" || checkLog.RunID != checkRunIDs[0] {
		t.Fatalf("check run log = %+v, want available non-empty log", checkLog)
	}

	repoRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID), nil)
	requireStatus(t, repoRes, http.StatusOK)
	var checkedRepo m63Repository
	repoRes.decode(t, &checkedRepo)
	if checkedRepo.LastStatus != "healthy" || checkedRepo.LastError != "" || checkedRepo.LastCheckedAt == nil {
		t.Fatalf("repository after healthy check = last_status=%q last_error_empty=%v last_checked_at_set=%v password_is_starred=%v",
			checkedRepo.LastStatus, checkedRepo.LastError == "", checkedRepo.LastCheckedAt != nil, checkedRepo.Password == "***")
	}

	for _, subset := range []string{"abc", "0%", "101%"} {
		res := server.api(t, http.MethodPost, checkRepoPath, map[string]any{"subset": subset})
		requireStatus(t, res, http.StatusBadRequest)
	}
	unknown := server.api(t, http.MethodPost, "/api/v1/repos/missing/check", nil)
	requireStatus(t, unknown, http.StatusNotFound)

	// Unreachable repository: the check completes with a failed run and marks
	// the repository unreachable with a non-empty sanitized last_error.
	const offlinePassword = "m63-check-offline-password-2026"
	offlineDir := filepath.Join(t.TempDir(), "m63-check-offline")
	offlineRepo := m63CreateLocalRepo(t, server, "m63-check-offline", offlineDir, offlinePassword)
	movedDir := offlineDir + ".moved"
	if err := os.Rename(offlineDir, movedDir); err != nil {
		t.Fatalf("move unreachable repository directory: %v", err)
	}
	defer func() { _ = os.Rename(movedDir, offlineDir) }()

	failRes := server.api(t, http.MethodPost, "/api/v1/repos/"+url.PathEscape(offlineRepo.ID)+"/check", nil)
	requireStatus(t, failRes, http.StatusOK)
	if bytes.Contains(failRes.Body, []byte(offlinePassword)) {
		t.Fatal("failed check response leaked repository password")
	}
	var failedRun run
	failRes.decode(t, &failedRun)
	if failedRun.Status != "failed" || failedRun.Error == "" ||
		strings.Contains(failedRun.Error, offlinePassword) {
		t.Fatalf("failed check run = id=%q status=%q error_nonempty=%v error_leaked_password=%v, want failed with sanitized error",
			failedRun.ID, failedRun.Status, failedRun.Error != "",
			strings.Contains(failedRun.Error, offlinePassword))
	}
	if failedRun.ExitCode == nil {
		t.Fatal("failed check run exit code = nil, want non-nil non-zero for a restic failure")
	}
	if *failedRun.ExitCode == 0 {
		t.Fatalf("failed check run exit code = %d, want non-zero", *failedRun.ExitCode)
	}
	offlineRepoRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(offlineRepo.ID), nil)
	requireStatus(t, offlineRepoRes, http.StatusOK)
	var failedRepo m63Repository
	offlineRepoRes.decode(t, &failedRepo)
	if failedRepo.LastStatus != "unreachable" || strings.TrimSpace(failedRepo.LastError) == "" ||
		strings.Contains(failedRepo.LastError, offlinePassword) || failedRepo.LastCheckedAt == nil {
		t.Fatalf("repository after failed check = last_status=%q last_error_nonempty=%v last_error_leaked_password=%v last_checked_at_set=%v, want unreachable with sanitized last_error",
			failedRepo.LastStatus, strings.TrimSpace(failedRepo.LastError) != "",
			strings.Contains(failedRepo.LastError, offlinePassword), failedRepo.LastCheckedAt != nil)
	}
	failLogRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(failedRun.ID)+"/log", nil)
	requireStatus(t, failLogRes, http.StatusOK)
	if bytes.Contains(failLogRes.Body, []byte(offlinePassword)) {
		t.Fatal("failed check log leaked repository password")
	}

	logs := server.logs.String()
	if strings.Contains(logs, repoPassword) || strings.Contains(logs, offlinePassword) {
		t.Fatal("server logs leaked repository password during check runs")
	}
}

func TestM63ReferencedDeleteConflictSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)
	const repoPassword = "m63-conflict-repository-password-2026"

	repoDir := filepath.Join(t.TempDir(), "m63-conflict-repo")
	repo := m63CreateLocalRepo(t, server, "m63-conflict-repo", repoDir, repoPassword)

	sourceDir := filepath.Join(t.TempDir(), "m63-conflict-source")
	if err := os.MkdirAll(sourceDir, 0o750); err != nil {
		t.Fatalf("create source directory: %v", err)
	}
	src := m63CreateSource(t, server, "m63-conflict-source", []string{sourceDir})
	backupName := "m63-conflict-backup"
	b := m63CreateBackup(t, server, backupName, repo.ID, &src.ID, nil, nil)

	deleteSource := server.api(t, http.MethodDelete, "/api/v1/sources/"+url.PathEscape(src.ID), nil)
	requireStatus(t, deleteSource, http.StatusConflict)
	if detail := m63ErrorDetail(t, deleteSource); !strings.Contains(detail, backupName) {
		t.Fatalf("referenced source delete detail = %q, want backup name %q", detail, backupName)
	}
	stillSource := server.api(t, http.MethodGet, "/api/v1/sources/"+url.PathEscape(src.ID), nil)
	requireStatus(t, stillSource, http.StatusOK)

	deleteRepo := server.api(t, http.MethodDelete, "/api/v1/repos/"+url.PathEscape(repo.ID), nil)
	requireStatus(t, deleteRepo, http.StatusConflict)
	if detail := m63ErrorDetail(t, deleteRepo); !strings.Contains(detail, backupName) {
		t.Fatalf("referenced repository delete detail = %q, want backup name %q", detail, backupName)
	}
	stillRepo := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID), nil)
	requireStatus(t, stillRepo, http.StatusOK)

	deletedBackup := server.api(t, http.MethodDelete, "/api/v1/backups/"+url.PathEscape(b.ID), nil)
	requireStatus(t, deletedBackup, http.StatusNoContent)
	deletedSource := server.api(t, http.MethodDelete, "/api/v1/sources/"+url.PathEscape(src.ID), nil)
	requireStatus(t, deletedSource, http.StatusNoContent)
	deletedRepo := server.api(t, http.MethodDelete, "/api/v1/repos/"+url.PathEscape(repo.ID), nil)
	requireStatus(t, deletedRepo, http.StatusNoContent)

	missingSource := server.api(t, http.MethodGet, "/api/v1/sources/"+url.PathEscape(src.ID), nil)
	requireStatus(t, missingSource, http.StatusNotFound)
	missingRepo := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID), nil)
	requireStatus(t, missingRepo, http.StatusNotFound)
}

func TestM63SourcesAndFSTreeContractSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)

	existingDir := filepath.Join(server.browseRoot, "m63-source-existing")
	if err := os.MkdirAll(existingDir, 0o750); err != nil {
		t.Fatalf("create existing source directory: %v", err)
	}
	writeFile(t, filepath.Join(existingDir, "present.txt"), "present\n")
	missingDir := filepath.Join(t.TempDir(), "m63-source-missing")
	if _, err := os.Stat(missingDir); !os.IsNotExist(err) {
		t.Fatalf("missing source path unexpectedly exists: %v", err)
	}

	createRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
		"name":  "m63-missing-paths-source",
		"paths": []string{existingDir, missingDir},
	})
	requireStatus(t, createRes, http.StatusCreated)
	var created source
	createRes.decode(t, &created)
	requireID(t, "source", created.ID)

	detailRes := server.api(t, http.MethodGet, "/api/v1/sources/"+url.PathEscape(created.ID), nil)
	requireStatus(t, detailRes, http.StatusOK)
	var detail m63SourceDetail
	detailRes.decode(t, &detail)
	if len(detail.MissingPaths) != 1 || detail.MissingPaths[0] != missingDir {
		t.Fatalf("source missing_paths = %v, want [%s]", detail.MissingPaths, missingDir)
	}
	for _, listed := range detail.MissingPaths {
		if listed == existingDir {
			t.Fatalf("source missing_paths unexpectedly includes existing path %s", existingDir)
		}
	}

	treeRoot := filepath.Join(server.browseRoot, "m63-tree-contract")
	if err := os.MkdirAll(filepath.Join(treeRoot, "folder"), 0o750); err != nil {
		t.Fatalf("create tree folder: %v", err)
	}
	writeFile(t, filepath.Join(treeRoot, "empty.txt"), "")
	writeFile(t, filepath.Join(treeRoot, "data.txt"), "hello")

	query := url.Values{}
	query.Set("path", treeRoot)
	query.Set("include_files", "true")
	treeRes := server.api(t, http.MethodGet, "/api/v1/fs/tree?"+query.Encode(), nil)
	requireStatus(t, treeRes, http.StatusOK)
	var treeBody struct {
		Path    string           `json:"path"`
		Entries []map[string]any `json:"entries"`
	}
	treeRes.decode(t, &treeBody)
	if treeBody.Path != treeRoot {
		t.Fatalf("fs/tree path = %q, want %q", treeBody.Path, treeRoot)
	}
	byName := make(map[string]map[string]any, len(treeBody.Entries))
	for _, entry := range treeBody.Entries {
		name, _ := entry["name"].(string)
		byName[name] = entry
	}
	folder, ok := byName["folder"]
	if !ok {
		t.Fatalf("fs/tree missing folder entry: %+v", treeBody.Entries)
	}
	if _, hasSize := folder["size"]; hasSize {
		t.Fatalf("fs/tree folder entry included size: %+v", folder)
	}
	empty, ok := byName["empty.txt"]
	if !ok {
		t.Fatalf("fs/tree missing empty.txt entry: %+v", treeBody.Entries)
	}
	emptySize, hasSize := empty["size"]
	if !hasSize || emptySize != float64(0) {
		t.Fatalf("fs/tree empty file size = %v (present=%v), want 0", emptySize, hasSize)
	}
	data, ok := byName["data.txt"]
	if !ok {
		t.Fatalf("fs/tree missing data.txt entry: %+v", treeBody.Entries)
	}
	dataSize, hasSize := data["size"]
	if !hasSize || dataSize != float64(len("hello")) {
		t.Fatalf("fs/tree data.txt size = %v (present=%v), want %d", dataSize, hasSize, len("hello"))
	}
}

func TestM63SecurityRegressionSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)
	const (
		repoPassword = "m63-security-repository-password-2026"
	)

	// Scan every API response in this test for the repository password without
	// ever printing the response body on failure.
	api := func(method, path string, payload any) *httpResult {
		t.Helper()
		res := server.api(t, method, path, payload)
		m63RequireNoSecret(t, res, repoPassword, "repository password")
		return res
	}

	repoDir := filepath.Join(t.TempDir(), "m63-security-repo")
	createRes := api(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "m63-security-repo",
		"type":     "local",
		"location": repoDir,
		"origin":   "init",
		"password": repoPassword,
	})
	requireStatus(t, createRes, http.StatusCreated)
	var repo m63Repository
	createRes.decode(t, &repo)
	requireID(t, "repository", repo.ID)
	if repo.Password != "***" {
		t.Fatalf("created repository password mask mismatch: is_starred=%v len=%d", repo.Password == "***", len(repo.Password))
	}

	listRepos := api(http.MethodGet, "/api/v1/repos", nil)
	requireStatus(t, listRepos, http.StatusOK)
	getRepo := api(http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID), nil)
	requireStatus(t, getRepo, http.StatusOK)
	var fetchedRepo m63Repository
	getRepo.decode(t, &fetchedRepo)
	if fetchedRepo.Password != "***" {
		t.Fatalf("repository response password mask mismatch: is_starred=%v len=%d", fetchedRepo.Password == "***", len(fetchedRepo.Password))
	}

	yamlRes := api(http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/yaml", nil)
	requireStatus(t, yamlRes, http.StatusOK)
	var repoYAML struct {
		YAML string `json:"yaml"`
	}
	yamlRes.decode(t, &repoYAML)
	if strings.Contains(repoYAML.YAML, repoPassword) ||
		strings.Contains(repoYAML.YAML, "password:") ||
		strings.Contains(repoYAML.YAML, "rest_password") {
		t.Fatal("repository YAML export contains password material")
	}

	sourceDir := filepath.Join(t.TempDir(), "m63-security-source")
	writeFile(t, filepath.Join(sourceDir, "secret-check.txt"), "content\n")
	sourceRes := api(http.MethodPost, "/api/v1/sources", map[string]any{
		"name":  "m63-security-source",
		"paths": []string{sourceDir},
	})
	requireStatus(t, sourceRes, http.StatusCreated)
	var src source
	sourceRes.decode(t, &src)
	requireID(t, "source", src.ID)

	backupRes := api(http.MethodPost, "/api/v1/backups", map[string]any{
		"name":      "m63-security-backup",
		"repo_id":   repo.ID,
		"source_id": src.ID,
	})
	requireStatus(t, backupRes, http.StatusCreated)
	var b backup
	backupRes.decode(t, &b)
	requireID(t, "backup", b.ID)

	startRes := api(http.MethodPost, "/api/v1/backups/"+url.PathEscape(b.ID)+"/backup", nil)
	requireStatus(t, startRes, http.StatusAccepted)
	var accepted run
	startRes.decode(t, &accepted)
	requireID(t, "run", accepted.ID)

	deadline := time.Now().Add(asyncTimeout)
	var completed run
	for {
		poll := api(http.MethodGet, "/api/v1/runs/"+url.PathEscape(accepted.ID), nil)
		requireStatus(t, poll, http.StatusOK)
		poll.decode(t, &completed)
		if jobRunTerminal(completed.Status) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s did not finish within %s", accepted.ID, asyncTimeout)
		}
		time.Sleep(pollInterval)
	}
	requireCompletedRun(t, completed)
	requireID(t, "Drey snapshot", completed.SnapshotID)

	runLogRes := api(http.MethodGet, "/api/v1/runs/"+url.PathEscape(accepted.ID)+"/log", nil)
	requireStatus(t, runLogRes, http.StatusOK)
	var runLog m63RunLog
	runLogRes.decode(t, &runLog)
	if !runLog.Available || strings.TrimSpace(runLog.Content) == "" {
		t.Fatalf("backup run log = %+v, want available non-empty content", runLog)
	}

	// Token creation uses the omitted append_only field and still yields an
	// append-only drey_rp_ token that is only returned once.
	tokenRes := api(http.MethodPost, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/tokens", map[string]any{
		"name": "m63-security-token",
	})
	m63RequireStatusNoBody(t, tokenRes, http.StatusCreated)
	createdToken := m63DecodeTokenResponse(t, tokenRes)
	requireID(t, "repo token", createdToken.ID)
	if !strings.HasPrefix(createdToken.Token, "drey_rp_") {
		t.Fatalf("created token has invalid scheme: %s", m63TokenSummary(createdToken))
	}
	randomPart := strings.TrimPrefix(createdToken.Token, "drey_rp_")
	if len(randomPart) < 4 {
		t.Fatalf("created token is too short: %s", m63TokenSummary(createdToken))
	}
	wantMasked := "drey_rp_••••" + randomPart[:4]
	if createdToken.Masked != wantMasked || !createdToken.AppendOnly {
		t.Fatalf("created token = %s, want masked_format_ok=%v append_only true",
			m63TokenSummary(createdToken),
			createdToken.Masked == wantMasked)
	}

	// Every non-creation response after this point must also avoid the token.
	listTokens := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/tokens", nil)
	m63RequireNoSecret(t, listTokens, repoPassword, "repository password")
	m63RequireStatusNoBody(t, listTokens, http.StatusOK)
	if bytes.Contains(listTokens.Body, []byte(createdToken.Token)) {
		t.Fatal("token list leaked plaintext repository token")
	}
	listBody := m63DecodeTokenList(t, listTokens)
	if len(listBody.Tokens) != 1 || listBody.Tokens[0].Token != "" ||
		listBody.Tokens[0].Masked != wantMasked || !listBody.Tokens[0].AppendOnly {
		t.Fatalf("token list = %s, want one masked append-only token without plaintext", m63TokenListSummary(listBody.Tokens))
	}

	// Use the token for a real external REST backup, then wait for the
	// asynchronous last_used_at update.
	externalDir := filepath.Join(t.TempDir(), "m63-security-external")
	writeFile(t, filepath.Join(externalDir, "external.txt"), "external snapshot\n")
	m63ResticBackupExternal(t, server, repo.Name, repoPassword, createdToken.Token, externalDir, "m63-security-external")

	deadline = time.Now().Add(asyncTimeout)
	var usedToken m63Token
	for {
		poll := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/tokens", nil)
		m63RequireNoSecret(t, poll, repoPassword, "repository password")
		m63RequireStatusNoBody(t, poll, http.StatusOK)
		if bytes.Contains(poll.Body, []byte(createdToken.Token)) {
			t.Fatal("token list leaked plaintext token while polling last_used_at")
		}
		polled := m63DecodeTokenList(t, poll)
		for _, tok := range polled.Tokens {
			if tok.ID == createdToken.ID {
				usedToken = tok
			}
		}
		if usedToken.LastUsedAt != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("token %s last_used_at was not set within %s", createdToken.ID, asyncTimeout)
		}
		time.Sleep(pollInterval)
	}

	snapshotsRes := api(http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/snapshots", nil)
	requireStatus(t, snapshotsRes, http.StatusOK)
	if bytes.Contains(snapshotsRes.Body, []byte(createdToken.Token)) {
		t.Fatal("snapshots response leaked plaintext repository token")
	}
	var repoSnaps snapshotList
	snapshotsRes.decode(t, &repoSnaps)
	if repoSnaps.Count < 2 {
		t.Fatalf("repository snapshots after external backup = %+v, want at least 2", repoSnaps)
	}
	externalSnapshotID := ""
	for _, snap := range repoSnaps.Snapshots {
		if snap.ID != completed.SnapshotID {
			externalSnapshotID = snap.ID
			break
		}
	}
	requireID(t, "external snapshot", externalSnapshotID)

	// DELETE /rest/<repo>/snapshots/<id> is refused and deletes nothing.
	delRes := m63RestRequest(t, server, http.MethodDelete,
		"/rest/"+url.PathEscape(repo.Name)+"/snapshots/"+externalSnapshotID, createdToken.Token, nil)
	requireStatus(t, delRes, http.StatusForbidden)
	ids := m63ResticSnapshotIDs(t, resticBin, repoDir, resticPasswordEnv(t, repoPassword))
	if !m63ContainsString(ids, completed.SnapshotID) || !m63ContainsString(ids, externalSnapshotID) {
		t.Fatalf("snapshots after rejected DELETE = %v, want both %s and %s", ids, completed.SnapshotID, externalSnapshotID)
	}

	// Agent/test YAML exports stay secret-free after the token and restic runs.
	yamlAfter := api(http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID)+"/yaml", nil)
	requireStatus(t, yamlAfter, http.StatusOK)
	if bytes.Contains(yamlAfter.Body, []byte(createdToken.Token)) {
		t.Fatal("repository YAML response leaked plaintext repository token")
	}

	logs := server.logs.String()
	if strings.Contains(logs, repoPassword) {
		t.Fatal("server logs leaked repository password")
	}
	if strings.Contains(logs, createdToken.Token) {
		t.Fatal("server logs leaked repository token")
	}
}

func TestM63RESTRepositoryBasicAuthSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)
	const repoPassword = "m63-rest-auth-repository-password-2026"

	// Repository A is the locally hosted repository whose /rest/<name>/ endpoint
	// Drey itself exposes.
	repoDirA := filepath.Join(t.TempDir(), "m63-rest-auth-local")
	repoA := m63CreateLocalRepo(t, server, "m63-rest-auth-local", repoDirA, repoPassword)

	// Persistent RepoToken for A provides the REST Basic Auth password.
	tokenRes := server.api(t, http.MethodPost, "/api/v1/repos/"+url.PathEscape(repoA.ID)+"/tokens", map[string]any{
		"name": "m63-rest-auth-agent",
	})
	m63RequireStatusNoBody(t, tokenRes, http.StatusCreated)
	m63RequireNoSecret(t, tokenRes, repoPassword, "repository password")
	createdToken := m63DecodeTokenResponse(t, tokenRes)
	requireID(t, "repo token", createdToken.ID)
	if !strings.HasPrefix(createdToken.Token, "drey_rp_") {
		t.Fatalf("created token has invalid scheme: %s", m63TokenSummary(createdToken))
	}
	if createdToken.Token == "" {
		t.Fatalf("created token response did not include one-time plaintext: %s", m63TokenSummary(createdToken))
	}
	restPassword := createdToken.Token

	// Repository B is a real type:"rest" repository attached to A through Drey's
	// own /rest/ backend with REST Basic Auth enabled.
	restLocation := m63RESTRepoURL(server, repoA.Name)
	createRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name":              "m63-rest-auth-attached",
		"type":              "rest",
		"location":          restLocation,
		"origin":            "attach",
		"password":          repoPassword,
		"rest_auth_enabled": true,
		"rest_username":     "drey",
		"rest_password":     restPassword,
	})
	m63RequireStatusNoBody(t, createRes, http.StatusCreated)
	m63RequireNoSecrets(t, createRes, "attached REST repository creation response", repoPassword, restPassword)
	if bytes.Contains(createRes.Body, []byte("rest_password")) {
		t.Fatal("attached REST repository creation response exposed rest_password field")
	}
	var repoB m63Repository
	if err := json.Unmarshal(createRes.Body, &repoB); err != nil {
		t.Fatalf("decode attached REST repository response: %v", err)
	}
	requireID(t, "attached repository", repoB.ID)
	if repoB.Name != "m63-rest-auth-attached" || repoB.Type != "rest" ||
		repoB.Location != restLocation || !repoB.RestAuthEnabled ||
		repoB.RestUsername != "drey" || repoB.Password != "***" {
		t.Fatalf("attached REST repository create response = name=%q type=%q location=%q rest_auth_enabled=%v rest_username=%q password_is_starred=%v",
			repoB.Name, repoB.Type, repoB.Location, repoB.RestAuthEnabled, repoB.RestUsername, repoB.Password == "***")
	}

	getRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repoB.ID), nil)
	m63RequireStatusNoBody(t, getRes, http.StatusOK)
	m63RequireNoSecrets(t, getRes, "attached REST repository detail response", repoPassword, restPassword)
	if bytes.Contains(getRes.Body, []byte("rest_password")) {
		t.Fatal("attached REST repository detail response exposed rest_password field")
	}
	var fetchedRepoB m63Repository
	if err := json.Unmarshal(getRes.Body, &fetchedRepoB); err != nil {
		t.Fatalf("decode attached REST repository detail: %v", err)
	}
	if fetchedRepoB.Type != "rest" || fetchedRepoB.Location != restLocation ||
		!fetchedRepoB.RestAuthEnabled || fetchedRepoB.RestUsername != "drey" ||
		fetchedRepoB.Password != "***" {
		t.Fatalf("attached REST repository detail = type=%q location=%q rest_auth_enabled=%v rest_username=%q password_is_starred=%v",
			fetchedRepoB.Type, fetchedRepoB.Location, fetchedRepoB.RestAuthEnabled, fetchedRepoB.RestUsername, fetchedRepoB.Password == "***")
	}

	yamlRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repoB.ID)+"/yaml", nil)
	m63RequireStatusNoBody(t, yamlRes, http.StatusOK)
	m63RequireNoSecrets(t, yamlRes, "attached REST repository YAML export", repoPassword, restPassword)
	if bytes.Contains(yamlRes.Body, []byte("rest_password")) || bytes.Contains(yamlRes.Body, []byte("password:")) {
		t.Fatal("attached REST repository YAML export exposed password material")
	}
	var yamlBody struct {
		YAML string `json:"yaml"`
	}
	if err := json.Unmarshal(yamlRes.Body, &yamlBody); err != nil {
		t.Fatalf("decode attached REST repository YAML response: %v", err)
	}
	if !strings.Contains(yamlBody.YAML, "rest_auth_enabled: true") ||
		!strings.Contains(yamlBody.YAML, "rest_username: drey") {
		t.Fatalf("attached REST repository YAML missing REST auth metadata:\n%s", yamlBody.YAML)
	}
	if strings.Contains(yamlBody.YAML, "rest_password") ||
		strings.Contains(yamlBody.YAML, "password:") {
		t.Fatal("attached REST repository YAML contains password fields")
	}

	// A real restic check against repository B must authenticate through the
	// injected RESTIC_REST_USERNAME / RESTIC_REST_PASSWORD environment.
	checkRes := server.api(t, http.MethodPost, "/api/v1/repos/"+url.PathEscape(repoB.ID)+"/check", nil)
	m63RequireStatusNoBody(t, checkRes, http.StatusOK)
	m63RequireNoSecrets(t, checkRes, "attached REST repository check response", repoPassword, restPassword)
	var checkRun run
	if err := json.Unmarshal(checkRes.Body, &checkRun); err != nil {
		t.Fatalf("decode attached REST repository check response: %v", err)
	}
	requireID(t, "REST check run", checkRun.ID)
	requireCompletedRun(t, checkRun)
	if checkRun.Operation != "check" || checkRun.RepoID != repoB.ID {
		t.Fatalf("REST check run = id=%q operation=%q repo_id=%q status=%q, want check for repo %s",
			checkRun.ID, checkRun.Operation, checkRun.RepoID, checkRun.Status, repoB.ID)
	}

	checkLogRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(checkRun.ID)+"/log", nil)
	m63RequireStatusNoBody(t, checkLogRes, http.StatusOK)
	m63RequireNoSecrets(t, checkLogRes, "attached REST repository check log", repoPassword, restPassword)
	var checkLog m63RunLog
	if err := json.Unmarshal(checkLogRes.Body, &checkLog); err != nil {
		t.Fatalf("decode attached REST repository check log: %v", err)
	}
	if !checkLog.Available || strings.TrimSpace(checkLog.Content) == "" || checkLog.RunID != checkRun.ID {
		t.Fatalf("REST check log = run_id=%q available=%v size_bytes=%d, want available non-empty log",
			checkLog.RunID, checkLog.Available, checkLog.SizeBytes)
	}

	afterCheckRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repoB.ID), nil)
	m63RequireStatusNoBody(t, afterCheckRes, http.StatusOK)
	m63RequireNoSecrets(t, afterCheckRes, "attached REST repository post-check response", repoPassword, restPassword)
	var checkedRepoB m63Repository
	if err := json.Unmarshal(afterCheckRes.Body, &checkedRepoB); err != nil {
		t.Fatalf("decode attached REST repository post-check detail: %v", err)
	}
	if checkedRepoB.LastStatus != "healthy" || checkedRepoB.LastError != "" ||
		checkedRepoB.LastCheckedAt == nil || !checkedRepoB.RestAuthEnabled ||
		checkedRepoB.RestUsername != "drey" {
		t.Fatalf("attached REST repository after check = last_status=%q last_checked_at_set=%v rest_auth_enabled=%v rest_username=%q last_error_empty=%v",
			checkedRepoB.LastStatus, checkedRepoB.LastCheckedAt != nil,
			checkedRepoB.RestAuthEnabled, checkedRepoB.RestUsername, checkedRepoB.LastError == "")
	}

	// The token was actually used for REST authentication; last_used_at is
	// recorded asynchronously and the token list never exposes plaintext.
	deadline := time.Now().Add(asyncTimeout)
	tokenUsed := false
	for {
		poll := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repoA.ID)+"/tokens", nil)
		m63RequireStatusNoBody(t, poll, http.StatusOK)
		m63RequireNoSecrets(t, poll, "token list while polling REST auth last_used_at", repoPassword, restPassword)
		polled := m63DecodeTokenList(t, poll)
		for _, tok := range polled.Tokens {
			if tok.ID == createdToken.ID && tok.LastUsedAt != nil {
				tokenUsed = true
			}
		}
		if tokenUsed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("REST token %s last_used_at was not set within %s", createdToken.ID, asyncTimeout)
		}
		time.Sleep(pollInterval)
	}

	logs := server.logs.String()
	if strings.Contains(logs, repoPassword) || strings.Contains(logs, restPassword) {
		t.Fatal("server logs leaked repository or REST Basic Auth password")
	}
}

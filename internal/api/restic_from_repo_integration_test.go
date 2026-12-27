package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
)

type stubAuthRecord struct {
	prefix string
	method string
	path   string
	auth   string
	user   string
	pass   string
	hasBA  bool
}

type restRepoConfig struct {
	dir  string
	user string
	pass string
	auth bool
}

// newBasicAuthResticRESTStub starts a minimal restic REST API v1/v2 server
// backed by local directories, enforcing optional per-prefix Basic Auth and
// recording every observed Authorization header.
func newBasicAuthResticRESTStub(t *testing.T, repos map[string]restRepoConfig) (*httptest.Server, func(prefix string) []stubAuthRecord) {
	t.Helper()
	var (
		mu      sync.Mutex
		records []stubAuthRecord
	)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/")
		prefix, rest, _ := strings.Cut(trimmed, "/")
		cfg, ok := repos[prefix]
		if !ok {
			http.NotFound(w, r)
			return
		}
		user, pass, hasBA := r.BasicAuth()
		mu.Lock()
		records = append(records, stubAuthRecord{
			prefix: prefix,
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
			user:   user,
			pass:   pass,
			hasBA:  hasBA,
		})
		mu.Unlock()

		if cfg.auth && (!hasBA || user != cfg.user || pass != cfg.pass) {
			w.Header().Set("WWW-Authenticate", `Basic realm="restic-stub"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		// Handle repository creation probe (`POST /{repo}/?create=true`).
		if rest == "" && r.Method == http.MethodPost && r.URL.Query().Get("create") == "true" {
			if err := os.MkdirAll(cfg.dir, 0o700); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}

		// Handle config endpoint.
		if rest == "config" {
			cfgPath := filepath.Join(cfg.dir, "config")
			switch r.Method {
			case http.MethodHead:
				st, err := os.Stat(cfgPath)
				if err != nil {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Length", jsonNum(st.Size()))
				w.WriteHeader(http.StatusOK)
			case http.MethodGet:
				data, err := os.ReadFile(cfgPath)
				if err != nil {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write(data)
			case http.MethodPost:
				if _, err := os.Stat(cfgPath); err == nil {
					http.Error(w, "exists", http.StatusForbidden)
					return
				}
				data, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				w.WriteHeader(http.StatusOK)
			default:
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}

		// Handle /{type}/ list endpoint (v1 and v2).
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 1 && r.Method == http.MethodGet {
			typ := parts[0]
			typeDir := filepath.Join(cfg.dir, typ)
			_ = os.MkdirAll(typeDir, 0o700)
			type entry struct {
				Name string `json:"name"`
				Size int64  `json:"size"`
			}
			var items []entry
			_ = filepath.WalkDir(typeDir, func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				info, err := d.Info()
				if err != nil {
					return nil
				}
				items = append(items, entry{Name: d.Name(), Size: info.Size()})
				return nil
			})
			if items == nil {
				items = []entry{}
			}
			w.Header().Set("Content-Type", "application/vnd.x.restic.rest.v2")
			_ = json.NewEncoder(w).Encode(items)
			return
		}

		if len(parts) != 2 {
			http.NotFound(w, r)
			return
		}
		typ, name := parts[0], parts[1]
		var target string
		if typ == "data" && len(name) >= 2 {
			target = filepath.Join(cfg.dir, typ, name[:2], name)
		} else {
			target = filepath.Join(cfg.dir, typ, name)
		}

		switch r.Method {
		case http.MethodHead, http.MethodGet:
			if _, err := os.Stat(target); err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeFile(w, r, target)
		case http.MethodPost:
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if err := os.WriteFile(target, data, 0o600); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	getRecords := func(prefix string) []stubAuthRecord {
		mu.Lock()
		defer mu.Unlock()
		var out []stubAuthRecord
		for _, rec := range records {
			if rec.prefix == prefix {
				out = append(out, rec)
			}
		}
		return out
	}
	return srv, getRecords
}

func jsonNum(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestResticBasicAuthFromRepositoryIntegration(t *testing.T) {
	resticBin, err := exec.LookPath("restic")
	if err != nil {
		t.Skip("restic not installed")
	}

	const (
		srcUser = "src-u"
		srcPass = "src-p@ss/1"
		dstUser = "dst-u"
		dstPass = "dst-p:ss/2"
		repoPW1 = "rest-src-repo-pw-1"
		repoPW2 = "rest-dst-repo-pw-2"
		repoPW3 = "rest-noauth-src-pw-3"
	)

	repos := map[string]restRepoConfig{
		"src":        {dir: filepath.Join(t.TempDir(), "src"), user: srcUser, pass: srcPass, auth: true},
		"dst":        {dir: filepath.Join(t.TempDir(), "dst"), user: dstUser, pass: dstPass, auth: true},
		"noauth-src": {dir: filepath.Join(t.TempDir(), "noauth-src"), auth: false},
	}
	for _, cfg := range repos {
		if err := os.MkdirAll(cfg.dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	srv, getRecords := newBasicAuthResticRESTStub(t, repos)
	baseURL := "rest:" + srv.URL

	srcRepo := core.Repository{
		Location: baseURL + "/src",
		Password: repoPW1,
		Env: []string{
			"RESTIC_REST_USERNAME=" + srcUser,
			"RESTIC_REST_PASSWORD=" + srcPass,
		},
	}
	dstRepo := core.Repository{
		Location: baseURL + "/dst",
		Password: repoPW2,
		Env: []string{
			"RESTIC_REST_USERNAME=" + dstUser,
			"RESTIC_REST_PASSWORD=" + dstPass,
		},
	}
	noAuthSrcRepo := core.Repository{
		Location: baseURL + "/noauth-src",
		Password: repoPW3,
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	runner := core.NewRunner(core.RunnerConfig{
		ResticPath: resticBin,
		Logger:     logger,
		Env:        []string{"RESTIC_CACHE_DIR=" + filepath.Join(t.TempDir(), "cache")},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Initialize authenticated source repository and create one snapshot.
	if _, err := runner.Init(ctx, srcRepo, core.InitOptions{}); err != nil {
		t.Fatalf("Init(src) error = %v", err)
	}
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "hello.txt"), []byte("option c test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dataDir)
	if _, err := runner.Backup(ctx, srcRepo, core.BackupOptions{Paths: []string{"."}, Host: "stub-host"}); err != nil {
		t.Fatalf("Backup(src) error = %v", err)
	}

	// (a) Init dst with --copy-chunker-params from Basic Auth REST src.
	// (b) Copy from Basic Auth REST src to Basic Auth REST dst with DIFFERENT creds.
	if _, err := runner.Init(ctx, dstRepo, core.InitOptions{CopyChunkerParamsFrom: &srcRepo}); err != nil {
		t.Fatalf("Init(dst --copy-chunker-params) error = %v", err)
	}
	copyRes, err := runner.Copy(ctx, core.CopyOptions{From: srcRepo, To: dstRepo})
	if err != nil {
		t.Fatalf("Copy(src -> dst) error = %v", err)
	}
	if copyRes.Status != core.StatusCompleted || copyRes.Summary == nil || copyRes.Summary.CopiedSnapshots != 1 {
		t.Fatalf("Copy(src -> dst) = %+v, summary = %+v, want 1 copied snapshot", copyRes.CommandResult, copyRes.Summary)
	}

	srcReqs := getRecords("src")
	dstReqs := getRecords("dst")
	if len(srcReqs) == 0 || len(dstReqs) == 0 {
		t.Fatalf("expected requests to both src (%d) and dst (%d)", len(srcReqs), len(dstReqs))
	}
	for _, rec := range srcReqs {
		if !rec.hasBA || rec.user != srcUser || rec.pass != srcPass {
			t.Fatalf("src request got unexpected BasicAuth: method=%s path=%s user=%q hasBA=%v", rec.method, rec.path, rec.user, rec.hasBA)
		}
	}
	for _, rec := range dstReqs {
		if !rec.hasBA || rec.user != dstUser || rec.pass != dstPass {
			t.Fatalf("dst request got unexpected BasicAuth: method=%s path=%s user=%q hasBA=%v", rec.method, rec.path, rec.user, rec.hasBA)
		}
	}

	// Verify chunker_polynomial matches between src and dst.
	readPoly := func(repo core.Repository) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, resticBin, "-r", repo.Location, "cat", "config")
		env := append(os.Environ(), "RESTIC_PASSWORD="+repo.Password)
		env = append(env, repo.Env...)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("cat config(%s) error = %v", repo.Location, err)
		}
		var cfg struct {
			ChunkerPolynomial string `json:"chunker_polynomial"`
		}
		if err := json.Unmarshal(out, &cfg); err != nil {
			t.Fatalf("unmarshal config: %v", err)
		}
		return cfg.ChunkerPolynomial
	}
	srcPoly := readPoly(srcRepo)
	dstPoly := readPoly(dstRepo)
	if srcPoly == "" || srcPoly != dstPoly {
		t.Fatalf("chunker_polynomial mismatch: src=%q dst=%q", srcPoly, dstPoly)
	}

	// (c) Unauthenticated REST src + Basic Auth REST dst: dst credentials must
	// NEVER be forwarded to the unauthenticated source server.
	if _, err := runner.Init(ctx, noAuthSrcRepo, core.InitOptions{}); err != nil {
		t.Fatalf("Init(noauth-src) error = %v", err)
	}
	if _, err := runner.Backup(ctx, noAuthSrcRepo, core.BackupOptions{Paths: []string{"."}, Host: "noauth-host"}); err != nil {
		t.Fatalf("Backup(noauth-src) error = %v", err)
	}
	noAuthCopy, err := runner.Copy(ctx, core.CopyOptions{From: noAuthSrcRepo, To: dstRepo})
	if err != nil {
		t.Fatalf("Copy(noauth-src -> dst) error = %v", err)
	}
	if noAuthCopy.Status != core.StatusCompleted || noAuthCopy.Summary == nil || noAuthCopy.Summary.CopiedSnapshots != 1 {
		t.Fatalf("Copy(noauth-src -> dst) = %+v, summary = %+v, want 1 copied snapshot", noAuthCopy.CommandResult, noAuthCopy.Summary)
	}
	noAuthReqs := getRecords("noauth-src")
	if len(noAuthReqs) == 0 {
		t.Fatal("expected requests to noauth-src")
	}
	noAuthHeaderSet := make(map[string]int)
	for _, rec := range noAuthReqs {
		if rec.user == dstUser || rec.pass == dstPass {
			t.Fatalf("destination REST credentials leaked to unauthenticated source: method=%s path=%s auth=%q", rec.method, rec.path, rec.auth)
		}
		noAuthHeaderSet[rec.auth]++
	}
	t.Logf("observed auth summary: src_reqs=%d (all matched src), dst_reqs=%d (all matched dst), noauth_src_reqs=%d auth_counts=%v, chunker_poly_match=true",
		len(srcReqs), len(dstReqs), len(noAuthReqs), noAuthHeaderSet)

	// Verify no secrets (raw or percent-encoded) leaked into output or DEBUG logs.
	encodedSrcPass := url.PathEscape(srcPass)
	encodedDstPass := url.PathEscape(dstPass)
	allLogs := logs.String()
	for _, secret := range []string{srcPass, dstPass, encodedSrcPass, encodedDstPass, repoPW1, repoPW2, repoPW3, srcUser + ":"} {
		if strings.Contains(allLogs, secret) {
			t.Fatalf("DEBUG logs leaked %q:\n%s", secret, allLogs)
		}
		if strings.Contains(copyRes.Output, secret) {
			t.Fatalf("Copy output leaked %q:\n%s", secret, copyRes.Output)
		}
	}
	if strings.Contains(allLogs, "--from-repo") {
		t.Fatalf("DEBUG logs must not include --from-repo:\n%s", allLogs)
	}
}

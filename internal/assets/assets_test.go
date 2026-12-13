package assets

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const indexHTML = "<!doctype html><html><body>Drey SPA</body></html>"

func spaFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":               &fstest.MapFile{Data: []byte(indexHTML)},
		"index.html.br":            &fstest.MapFile{Data: []byte("BR-INDEX")},
		"index.html.gz":            &fstest.MapFile{Data: []byte("GZ-INDEX")},
		"_app/immutable/app.js":    &fstest.MapFile{Data: []byte("console.log('app')")},
		"_app/immutable/app.js.br": &fstest.MapFile{Data: []byte("BR-JS")},
		"_app/immutable/app.js.gz": &fstest.MapFile{Data: []byte("GZ-JS")},
		"robots.txt":               &fstest.MapFile{Data: []byte("User-agent: *")},
		".gitkeep":                 &fstest.MapFile{Data: nil},
		"nested/.hidden":           &fstest.MapFile{Data: []byte("secret")},
	}
}

func serve(t *testing.T, handler http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func requestWithPath(method, requestPath string) *http.Request {
	req := httptest.NewRequest(method, "/", nil)
	req.URL.Path = requestPath
	return req
}

func TestServesIndexAtRootAndIndexPath(t *testing.T) {
	handler := NewHandler(spaFS())
	for _, target := range []string{"/", "/index.html"} {
		rec := serve(t, handler, http.MethodGet, target, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", target, rec.Code)
		}
		if rec.Body.String() != indexHTML {
			t.Fatalf("GET %s body = %q, want the SPA index", target, rec.Body.String())
		}
		if contentType := rec.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want text/html", target, contentType)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("GET %s Cache-Control = %q, want no-cache", target, got)
		}
	}
}

func TestImmutableAssetsAndStaticCacheHeaders(t *testing.T) {
	handler := NewHandler(spaFS())
	rec := serve(t, handler, http.MethodGet, "/_app/immutable/app.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("immutable asset status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("immutable Cache-Control = %q", got)
	}
	if contentType := rec.Header().Get("Content-Type"); !strings.Contains(contentType, "javascript") {
		t.Fatalf("immutable Content-Type = %q, want javascript", contentType)
	}

	static := serve(t, handler, http.MethodGet, "/robots.txt", nil)
	if got := static.Header().Get("Cache-Control"); got != "public, max-age=3600" {
		t.Fatalf("static Cache-Control = %q", got)
	}
}

func TestPrecompressedAssetsPreferBrotliAndUseUncompressedContentType(t *testing.T) {
	handler := NewHandler(spaFS())

	br := serve(t, handler, http.MethodGet, "/_app/immutable/app.js", map[string]string{
		"Accept-Encoding": "gzip, br;q=0.8",
	})
	if br.Code != http.StatusOK || br.Body.String() != "BR-JS" {
		t.Fatalf("brotli response = %d %q, want the .br sidecar", br.Code, br.Body.String())
	}
	if got := br.Header().Get("Content-Encoding"); got != "br" {
		t.Fatalf("Content-Encoding = %q, want br", got)
	}
	if got := br.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", got)
	}
	if contentType := br.Header().Get("Content-Type"); !strings.Contains(contentType, "javascript") {
		t.Fatalf("compressed Content-Type = %q, want javascript based on app.js", contentType)
	}

	gzip := serve(t, handler, http.MethodGet, "/_app/immutable/app.js", map[string]string{
		"Accept-Encoding": "gzip",
	})
	if gzip.Body.String() != "GZ-JS" || gzip.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip response = %q encoding %q", gzip.Body.String(), gzip.Header().Get("Content-Encoding"))
	}

	disabled := serve(t, handler, http.MethodGet, "/_app/immutable/app.js", map[string]string{
		"Accept-Encoding": "br;q=0, gzip",
	})
	if disabled.Body.String() != "GZ-JS" || disabled.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("br;q=0 should fall back to gzip, got %q / %q", disabled.Body.String(), disabled.Header().Get("Content-Encoding"))
	}
}

func TestRawPrecompressedPathsAreNotServed(t *testing.T) {
	handler := NewHandler(spaFS())
	for _, target := range []string{"/index.html.br", "/index.html.gz", "/_app/immutable/app.js.br"} {
		if rec := serve(t, handler, http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", target, rec.Code)
		}
	}
}

func TestSPAFallbackSupportsPrecompression(t *testing.T) {
	handler := NewHandler(spaFS())
	for _, target := range []string{"/repositories", "/runs"} {
		rec := serve(t, handler, http.MethodGet, target, nil)
		if rec.Code != http.StatusOK || rec.Body.String() != indexHTML {
			t.Fatalf("GET %s = %d %q, want index fallback", target, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("GET %s Cache-Control = %q, want no-cache", target, got)
		}
	}

	compressed := serve(t, handler, http.MethodGet, "/repositories", map[string]string{
		"Accept-Encoding": "gzip",
	})
	if compressed.Body.String() != "GZ-INDEX" {
		t.Fatalf("compressed fallback body = %q, want the index.gz sidecar", compressed.Body.String())
	}
	if got := compressed.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("compressed fallback Content-Encoding = %q, want gzip", got)
	}
	if contentType := compressed.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("compressed fallback Content-Type = %q, want text/html", contentType)
	}
}

func TestMissingAssetDoesNotFallBackToIndex(t *testing.T) {
	handler := NewHandler(spaFS())
	for _, target := range []string{"/missing.js", "/missing.css", "/missing.map"} {
		if rec := serve(t, handler, http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", target, rec.Code)
		}
	}
}

func TestRejectsDotPrefixedSegments(t *testing.T) {
	handler := NewHandler(spaFS())
	for _, target := range []string{"/.gitkeep", "/.env", "/nested/.hidden"} {
		if rec := serve(t, handler, http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", target, rec.Code)
		}
	}
}

func TestTraversalAndBackslashPathsAreRejected(t *testing.T) {
	handler := NewHandler(spaFS())
	paths := []string{"/../index.html", "/%2e%2e/index.html", "/a/../../index.html", `/a\..\index.html`}
	for _, requestPath := range paths {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, requestWithPath(http.MethodGet, requestPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("path %q status = %d, want 404", requestPath, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "Drey SPA") {
			t.Fatalf("path %q served the SPA index", requestPath)
		}
	}
}

func TestMissingIndexReturnsServiceUnavailable(t *testing.T) {
	handler := NewHandler(fstest.MapFS{
		"_app/immutable/app.js": &fstest.MapFile{Data: []byte("const app = 1")},
	})
	for _, target := range []string{"/", "/repositories", "/runs"} {
		rec := serve(t, handler, http.MethodGet, target, nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET %s status = %d, want 503", target, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "make web-build") {
			t.Fatalf("GET %s body = %q, want build instruction", target, rec.Body.String())
		}
	}
}

func TestOnlyGetAndHeadAreAllowed(t *testing.T) {
	handler := NewHandler(spaFS())
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := serve(t, handler, method, "/", nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s / status = %d, want 405", method, rec.Code)
		}
		if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
			t.Fatalf("%s Allow = %q, want GET, HEAD", method, got)
		}
	}
}

func TestHeadRequestsHaveHeadersButNoBody(t *testing.T) {
	handler := NewHandler(spaFS())
	rec := serve(t, handler, http.MethodHead, "/_app/immutable/app.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD body = %q, want empty", rec.Body.String())
	}
	if rec.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD response is missing Content-Length")
	}
}

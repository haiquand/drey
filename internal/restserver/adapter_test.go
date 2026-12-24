package restserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	upstreamrepo "github.com/restic/rest-server/repo"
)

// TestPathValidationMatchesUpstreamProtocol proves our stricter path validation
// accepts exactly the paths upstream restic/rest-server understands, so the
// wrapper cannot reject valid restic traffic or let through something upstream
// would misparse.
func TestPathValidationMatchesUpstreamProtocol(t *testing.T) {
	t.Parallel()
	if len(objectTypes) != len(upstreamrepo.ObjectTypes) {
		t.Fatalf("object type count = %d, want %d (upstream)", len(objectTypes), len(upstreamrepo.ObjectTypes))
	}
	for _, objectType := range upstreamrepo.ObjectTypes {
		if _, ok := objectTypes[objectType]; !ok {
			t.Fatalf("upstream object type %q is missing from our table", objectType)
		}
	}

	if len(fileTypes) != len(upstreamrepo.FileTypes) {
		t.Fatalf("file type count = %d, want %d (upstream)", len(fileTypes), len(upstreamrepo.FileTypes))
	}
	for _, fileType := range upstreamrepo.FileTypes {
		if _, ok := fileTypes[fileType]; !ok {
			t.Fatalf("upstream file type %q is missing from our table", fileType)
		}
		if canonical, ok := canonicalRemainder("/" + fileType); !ok || canonical != "/"+fileType {
			t.Fatalf("canonicalRemainder(/%s) = %q, %v", fileType, canonical, ok)
		}
	}

	// Every blob path upstream accepts must be accepted by us.
	for _, objectType := range upstreamrepo.ObjectTypes {
		for _, path := range []string{"/" + objectType + "/", "/" + objectType + "/" + validBlobID} {
			if !upstreamrepo.BlobPathRE.MatchString(path) {
				t.Fatalf("upstream regex rejects %q", path)
			}
			if _, ok := canonicalRemainder(path); !ok {
				t.Fatalf("we reject %q but upstream accepts it", path)
			}
		}
	}
	if _, ok := canonicalRemainder("/"); !ok {
		t.Fatal("we reject the repository root path")
	}

	// Paths we reject must not be blob paths upstream would serve either.
	for _, path := range []string{
		"/secrets",
		"/snapshots/not-a-hex-id",
		"/data/" + strings.ToUpper(validBlobID),
		"/snapshots/" + validBlobID + "/extra",
		"/config/" + validBlobID,
	} {
		if upstreamrepo.BlobPathRE.MatchString(path) {
			t.Fatalf("upstream accepts %q, so our rejection would be a false negative", path)
		}
		if _, ok := canonicalRemainder(path); ok {
			t.Fatalf("we accept %q, want rejection", path)
		}
	}
}

func TestLocalRepoHandlerFactoryValidation(t *testing.T) {
	t.Parallel()
	factory := LocalRepoHandlerFactory{}

	if _, err := factory.NewRepoHandler(nil, false); err == nil {
		t.Fatal("NewRepoHandler(nil) error = nil, want error")
	}
	if _, err := factory.NewRepoHandler(&Repo{Name: "no-location"}, false); err == nil {
		t.Fatal("NewRepoHandler(empty location) error = nil, want error")
	}

	dir := t.TempDir()
	readWrite, err := factory.NewRepoHandler(&Repo{Name: testRepoName, Location: dir}, false)
	if err != nil {
		t.Fatalf("NewRepoHandler() error = %v", err)
	}
	appendOnly, err := factory.NewRepoHandler(&Repo{Name: testRepoName, Location: dir}, true)
	if err != nil {
		t.Fatalf("NewRepoHandler(append-only) error = %v", err)
	}
	if readWrite == nil || appendOnly == nil {
		t.Fatal("factory returned a nil handler")
	}
	if readWrite == appendOnly {
		t.Fatal("append-only and read-write modes must not share a handler")
	}
}

// TestUpstreamAppendOnlyContract pins the upstream behaviour this package relies
// on: append-only forbids DELETE with 403, except under locks/ so that
// `restic unlock` keeps working.
func TestUpstreamAppendOnlyContract(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	appendOnly, err := upstreamrepo.New(dir, upstreamrepo.Options{AppendOnly: true})
	if err != nil {
		t.Fatalf("upstream New(append-only) error = %v", err)
	}
	readWrite, err := upstreamrepo.New(dir, upstreamrepo.Options{})
	if err != nil {
		t.Fatalf("upstream New() error = %v", err)
	}

	tests := []struct {
		name    string
		handler http.Handler
		target  string
		want    int
	}{
		{"append-only blocks snapshot delete", appendOnly, "/snapshots/" + validBlobID, http.StatusForbidden},
		{"append-only blocks data delete", appendOnly, "/data/" + validBlobID, http.StatusForbidden},
		{"append-only blocks config delete", appendOnly, "/config", http.StatusForbidden},
		{"append-only allows lock delete", appendOnly, "/locks/" + validBlobID, http.StatusOK},
		{"read-write allows snapshot delete", readWrite, "/snapshots/" + validBlobID, http.StatusOK},
		{"read-write allows config delete", readWrite, "/config", http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, tc.target, nil))
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

package restserver

import (
	"fmt"
	"net/http"

	// The only place in Drey that imports upstream restic/rest-server. The
	// import is confined to the per-repository protocol handler; see the notes
	// on the inspected APIs below.
	upstreamrepo "github.com/restic/rest-server/repo"
)

// Upstream dependency notes (github.com/restic/rest-server v0.15.0)
//
// Inspected exported APIs:
//
//	package restserver (root): type Server, NewHandler(*Server) (http.Handler, error).
//	    This is the whole stand-alone server: it owns htpasswd/proxy
//	    authentication, metrics, logging and a two-level folder layout
//	    (MaxFolderDepth). Drey already authenticates per Agent token and resolves
//	    a single repository per path, so this layer would have to be bypassed.
//
//	package repo: type Options{AppendOnly, Debug, NoVerifyUpload, PanicOnError,
//	    BlobMetricFunc, QuotaManager, FsyncWarning, GroupAccessible},
//	    New(path string, Options) (*Handler, error), Handler implements
//	    http.Handler.
//	    This is the REST protocol implementation for exactly one repository and
//	    is what Drey delegates to. Its append-only mode already implements the
//	    rule Drey needs (DELETE is refused with 403 unless the object type is
//	    "locks"), so per-token enforcement reuses upstream behaviour instead of
//	    re-implementing the protocol's delete paths.
//
//	package quota: Manager, used through Options.QuotaManager; not configured.
//
// Upstream's exported protocol tables (repo.BlobPathRE, repo.ObjectTypes,
// repo.FileTypes) are asserted against our own path validation in
// adapter_test.go so the two cannot drift apart.

// compile-time proof that the upstream handler is usable as an http.Handler.
var _ http.Handler = (*upstreamrepo.Handler)(nil)

// LocalRepoHandlerFactory serves repositories stored on the local filesystem.
// The zero value is ready to use.
type LocalRepoHandlerFactory struct{}

// NewRepoHandler builds the upstream protocol handler for repository. appendOnly
// selects upstream's append-only mode, which rejects DELETE with 403 except for
// lock files so `restic unlock` still works.
func (LocalRepoHandlerFactory) NewRepoHandler(repository *Repo, appendOnly bool) (http.Handler, error) {
	if repository == nil {
		return nil, fmt.Errorf("restserver: repository is required")
	}
	if repository.Location == "" {
		return nil, fmt.Errorf("restserver: repository %q has no location", repository.Name)
	}
	handler, err := upstreamrepo.New(repository.Location, upstreamrepo.Options{
		AppendOnly: appendOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("restserver: build upstream handler for %q: %w", repository.Name, err)
	}
	return handler, nil
}

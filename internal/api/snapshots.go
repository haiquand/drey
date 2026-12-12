package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/core"
)

type snapshotListResponse struct {
	Snapshots []core.Snapshot `json:"snapshots"`
	Count     int             `json:"count"`
}

// handleListSnapshots runs `restic snapshots` against the repository through the
// core runner. The password is decrypted for the lifetime of the call only.
func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	repository, err := s.store.GetRepository(r.Context(), chi.URLParam(r, "repoID"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	password, err := s.store.DecryptRepositoryPassword(repository)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	result, err := s.restic.Snapshots(r.Context(), core.Repository{
		Location: repository.Location,
		Password: string(password),
	}, core.SnapshotsOptions{})
	if err != nil {
		writeResticErrorStatus(w, http.StatusBadGateway, err, password)
		return
	}
	snapshots := result.Snapshots
	if snapshots == nil {
		snapshots = []core.Snapshot{}
	}
	writeJSON(w, http.StatusOK, snapshotListResponse{Snapshots: snapshots, Count: len(snapshots)})
}

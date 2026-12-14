package api

import "github.com/haiquand/drey/internal/core"

// snapshotResponse is a restic snapshot plus API-only presentation metadata.
type snapshotResponse struct {
	core.Snapshot
	IsLatest bool `json:"is_latest"`
}

type snapshotListResponse struct {
	Snapshots []snapshotResponse `json:"snapshots"`
	Count     int                `json:"count"`
}

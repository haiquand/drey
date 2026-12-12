package api

import "github.com/haiquand/drey/internal/core"

type snapshotListResponse struct {
	Snapshots []core.Snapshot `json:"snapshots"`
	Count     int             `json:"count"`
}

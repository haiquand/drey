package main

import (
	"log/slog"

	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/version"
)

// newAPIServerWithStub builds the control plane with a stub restic runner so the
// routing test does not depend on the restic binary.
func newAPIServerWithStub(st *store.Store, bus *core.EventBus, restHandler *restserver.Handler, logger *slog.Logger) (*api.Server, error) {
	return api.New(api.Config{
		Store:                st,
		Restic:               stubRestic{},
		Events:               bus,
		InvalidateRepository: restHandler.InvalidateRepository,
		Version:              version.Version,
		Logger:               logger,
	})
}

// Command drey-agent runs the standalone remote Agent daemon. It connects
// outbound to drey-server over WebSocket using a pre-shared drey_ag_ bearer
// token, receives run.dispatch commands, executes local restic backups via
// internal/core and streams run.event/run.result frames back to the server.
//
// It deliberately imports no server, store, API or asset packages.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/haiquand/drey/internal/logging"
	"github.com/haiquand/drey/internal/version"
)

// versionString is resolved at startup and mirrored in hello frames.
var versionString = version.Version

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "drey-agent:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	cfg, err := loadConfig(args, getenv)
	if err != nil {
		return err
	}
	if cfg.ShowVersion {
		_, err := fmt.Fprintln(stdout, version.Info("drey-agent"))
		return err
	}
	logger := logging.NewLogger(stderr, cfg.LogLevel, cfg.LogFormat)
	if cfg.TokenFileWarning != "" {
		logger.Warn(cfg.TokenFileWarning)
	}
	if isPlaintextRemoteServer(cfg.ServerURL) {
		logger.Warn("plaintext WebSocket connection to non-loopback server; use wss:// to protect the Agent token and run data",
			"server", wsEndpoint(cfg.ServerURL))
	}
	logger.Info("drey-agent starting",
		"server", wsEndpoint(cfg.ServerURL),
		"restic_bin", cfg.ResticPath,
		"insecure_skip_verify", cfg.InsecureSkipVerify,
	)

	client := newAgentClient(cfg, logger, defaultAgentOptions())
	defer client.Close()
	return client.run(ctx)
}

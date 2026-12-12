//go:build windows

package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"time"
)

const (
	// commandProcessGroupIsolation reports whether cancellation tears down the
	// complete restic process tree. Windows uses taskkill /T below.
	commandProcessGroupIsolation = true

	// windowsTaskkillTimeout bounds the helper used to terminate a process
	// tree, so cancellation cannot wait indefinitely on taskkill itself.
	windowsTaskkillTimeout = 2 * time.Second
)

func configureCommandProcessGroup(cmd *exec.Cmd) {
	// Windows process-tree teardown is performed by taskkill in
	// killCommandProcessGroup. No SysProcAttr process-group flag is needed.
}

// killCommandProcessGroup terminates the restic process tree. It is bounded by
// windowsTaskkillTimeout and falls back to directly killing the root process
// if taskkill is missing, times out, or fails.
func killCommandProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}

	ctx, cancel := context.WithTimeout(context.Background(), windowsTaskkillTimeout)
	defer cancel()
	taskkill := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	if err := taskkill.Run(); err == nil {
		return nil
	}

	// The root process may already be gone, or taskkill may be unavailable.
	// Directly killing the root process is the best bounded fallback; any
	// lingering descendants are then bounded by cmd.WaitDelay.
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

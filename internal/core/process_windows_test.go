//go:build windows

package core

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestWindowsTaskkillTimeoutIsBounded(t *testing.T) {
	t.Parallel()
	if windowsTaskkillTimeout <= 0 {
		t.Fatalf("windowsTaskkillTimeout = %s, want a positive duration", windowsTaskkillTimeout)
	}
	if windowsTaskkillTimeout >= commandWaitDelay {
		t.Fatalf("windowsTaskkillTimeout (%s) must be less than commandWaitDelay (%s)", windowsTaskkillTimeout, commandWaitDelay)
	}
}

func TestWindowsKillCommandProcessGroupWithoutStartedProcess(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("cmd.exe")
	if err := killCommandProcessGroup(cmd); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("killCommandProcessGroup() error = %v, want os.ErrProcessDone", err)
	}
}

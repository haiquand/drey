//go:build windows

package core

import (
	"os"
	"os/exec"
)

// commandProcessGroupIsolation reports whether commands run in their own
// process group and cancellation tears down the entire group.
const commandProcessGroupIsolation = false

func configureCommandProcessGroup(cmd *exec.Cmd) {
	// Windows does not support Unix-style process groups. The default direct
	// process kill plus cmd.WaitDelay is the fallback teardown path.
}

func killCommandProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	return cmd.Process.Kill()
}

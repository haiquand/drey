//go:build !aix && !android && !darwin && !dragonfly && !freebsd && !illumos && !ios && !linux && !netbsd && !openbsd && !solaris && !windows

package core

import (
	"os"
	"os/exec"
)

// commandProcessGroupIsolation reports whether commands run in their own
// process group and cancellation tears down the entire group.
const commandProcessGroupIsolation = false

func configureCommandProcessGroup(cmd *exec.Cmd) {
	// Process groups are not supported on this platform. The default direct
	// process kill plus cmd.WaitDelay is the fallback teardown path.
}

func killCommandProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	return cmd.Process.Kill()
}

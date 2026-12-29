package transcode

import (
	"os/exec"
	"syscall"
)

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// Kill entire process group so child workers never leak or hold pipes open.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

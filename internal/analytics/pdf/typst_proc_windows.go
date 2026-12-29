package pdf

import "os/exec"

func configureTypstProcessGroup(cmd *exec.Cmd) {
	// Default exec.CommandContext kills the process on Windows.
	_ = cmd
}

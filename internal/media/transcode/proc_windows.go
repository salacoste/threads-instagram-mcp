package transcode

import "os/exec"

func configureProcessGroup(cmd *exec.Cmd) {
	// Default exec.CommandContext kills the process on Windows.
	_ = cmd
}

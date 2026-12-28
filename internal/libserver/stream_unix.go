//go:build !windows

package libserver

import (
	"os/exec"
	"syscall"
)

func pauseStreamProc(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process == nil {
		return false
	}
	return cmd.Process.Signal(syscall.SIGSTOP) == nil
}

func resumeStreamProc(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGCONT)
}

func hlsFallbackReadrateArgs() []string { return nil }

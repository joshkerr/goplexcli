//go:build windows

package libserver

import "os/exec"

func pauseStreamProc(_ *exec.Cmd) bool { return false }

func resumeStreamProc(_ *exec.Cmd) {}

func hlsFallbackReadrateArgs() []string { return []string{"-readrate", "4"} }

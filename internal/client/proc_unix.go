//go:build !windows

package client

import (
	"os/exec"
	"syscall"
)

// isolate puts the server in its own process group, so that launchers such as
// npx can be stopped together with the server they spawn.
func isolate(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func terminate(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }

func kill(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

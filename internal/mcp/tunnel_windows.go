package mcp

import (
	"os/exec"
	"syscall"
)

func configureTunnelProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

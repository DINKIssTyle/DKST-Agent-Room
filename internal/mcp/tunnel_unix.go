//go:build !windows

package mcp

import "os/exec"

func configureTunnelProcess(cmd *exec.Cmd) {}

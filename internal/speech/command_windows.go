package speech

import (
	"context"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func backgroundCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	// Keep stdin and captured output available without allocating a console for uv or Python.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
	return cmd
}

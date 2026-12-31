package vpn

import (
	"context"
	"go-sing/internal/elevation"
	"go-sing/internal/supervisor"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func launchSupervisor(ctx context.Context, handover *supervisor.Handover) (session, error) {
	return supervisor.Launch(ctx, handover)
}

func isElevated() bool {
	return elevation.IsElevated()
}

func hiddenCommand(ctx context.Context, exe string, arguments ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, arguments...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

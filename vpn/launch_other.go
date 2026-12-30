//go:build !windows

package vpn

import (
	"context"
	"go-sing/internal/supervisor"
	"os/exec"
)

func launchSupervisor(context.Context, *supervisor.Handover) (session, error) {
	return nil, errNotWindows
}

func isElevated() bool {
	return true
}

func hiddenCommand(ctx context.Context, exe string, arguments ...string) *exec.Cmd {
	return exec.CommandContext(ctx, exe, arguments...)
}

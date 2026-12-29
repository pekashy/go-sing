//go:build !windows

package vpn

import (
	"context"
	"os/exec"
)

func launchSupervisor(context.Context) (session, error) {
	return nil, errNotWindows
}

func isElevated() bool {
	return true
}

func hiddenCommand(ctx context.Context, exe string, arguments ...string) *exec.Cmd {
	return exec.CommandContext(ctx, exe, arguments...)
}

//go:build windows

package e2e

import (
	"golang.org/x/sys/windows"
)

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procPostMessageW        = user32.NewProc("PostMessageW")
	procSendMessageTimeoutW = user32.NewProc("SendMessageTimeoutW")
	procGetWindowTextW      = user32.NewProc("GetWindowTextW")
	procClientToScreen      = user32.NewProc("ClientToScreen")
	procSetCursorPos        = user32.NewProc("SetCursorPos")
	procSendInput           = user32.NewProc("SendInput")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procIsIconic            = user32.NewProc("IsIconic")
	procFindWindowW         = user32.NewProc("FindWindowW")
	procFindWindowExW       = user32.NewProc("FindWindowExW")

	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	procVirtualAllocEx = kernel32.NewProc("VirtualAllocEx")
	procVirtualFreeEx  = kernel32.NewProc("VirtualFreeEx")
)

const (
	wmNull       = 0x0000
	wmClose      = 0x0010
	wmSysCommand = 0x0112
	scMinimize   = 0xF020

	smtoAbortIfHung = 0x0002

	tbGetButton   = 0x0417
	tbButtonCount = 0x0418

	mouseeventfLeftDown = 0x0002
	mouseeventfLeftUp   = 0x0004
)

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
	procCreateWindowExW     = user32.NewProc("CreateWindowExW")
	procSetWindowTextW      = user32.NewProc("SetWindowTextW")
	procSendMessageW        = user32.NewProc("SendMessageW")
	procGetMessageW         = user32.NewProc("GetMessageW")
	procDispatchMessageW    = user32.NewProc("DispatchMessageW")
	procGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	procIsWindowEnabled     = user32.NewProc("IsWindowEnabled")
	procGetParent           = user32.NewProc("GetParent")
	procGetDlgCtrlID        = user32.NewProc("GetDlgCtrlID")

	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	procVirtualAllocEx = kernel32.NewProc("VirtualAllocEx")
	procVirtualFreeEx  = kernel32.NewProc("VirtualFreeEx")

	shell32                    = windows.NewLazySystemDLL("shell32.dll")
	procShellNotifyIconGetRect = shell32.NewProc("Shell_NotifyIconGetRect")

	gdi32                     = windows.NewLazySystemDLL("gdi32.dll")
	procCreateFontW           = gdi32.NewProc("CreateFontW")
	procCreateCompatibleDC    = gdi32.NewProc("CreateCompatibleDC")
	procSelectObject          = gdi32.NewProc("SelectObject")
	procGetTextExtentPoint32W = gdi32.NewProc("GetTextExtentPoint32W")
)

const (
	wmNull          = 0x0000
	wmClose         = 0x0010
	wmGetText       = 0x000D
	wmGetTextLength = 0x000E
	wmSetFont       = 0x0030
	wmCommand       = 0x0111
	wmSysCommand    = 0x0112
	wmApp           = 0x8000
	scMinimize      = 0xF020
	bnClicked       = 0

	smtoNormal      = 0x0000
	smtoAbortIfHung = 0x0002

	tbGetButton   = 0x0417
	tbButtonCount = 0x0418

	mouseeventfLeftDown = 0x0002
	mouseeventfLeftUp   = 0x0004

	wsPopup          = 0x80000000
	wsVisible        = 0x10000000
	wsBorder         = 0x00800000
	wsExTopmost      = 0x00000008
	wsExToolWindow   = 0x00000080
	wsExNoActivate   = 0x08000000
	ssLeftNoWordWrap = 0x000C
	ssNoPrefix       = 0x0080
	ssCenterImage    = 0x0200
	smCxScreen       = 0
)

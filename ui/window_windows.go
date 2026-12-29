package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
	"golang.org/x/sys/windows"
)

var (
	user32         = windows.NewLazySystemDLL("user32.dll")
	procIsIconic   = user32.NewProc("IsIconic")
	procShowWindow = user32.NewProc("ShowWindow")
)

// restoreIfMinimised is needed because the toolkit's Show leaves a minimised window minimised.
func restoreIfMinimised(window fyne.Window) {
	native, ok := window.(driver.NativeWindow)
	if !ok {
		return
	}
	native.RunNative(func(context any) {
		handle, ok := context.(driver.WindowsWindowContext)
		if !ok || handle.HWND == 0 {
			return
		}
		if minimised, _, _ := procIsIconic.Call(handle.HWND); minimised != 0 {
			procShowWindow.Call(handle.HWND, windows.SW_RESTORE)
		}
	})
}

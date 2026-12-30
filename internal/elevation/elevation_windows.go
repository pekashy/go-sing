package elevation

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var ErrCancelled = errors.New("administrator rights were not granted: the Windows prompt was cancelled")

var procShellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
	seeMaskFlagNoUI       = 0x00000400
)

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	hwnd       windows.Handle
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    windows.Handle
	idList     uintptr
	class      *uint16
	classKey   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// The caller closes the process handle that StartElevated returns.
func StartElevated(exe, arguments string) (windows.Handle, error) {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	parameters, err := windows.UTF16PtrFromString(arguments)
	if err != nil {
		return 0, err
	}

	// The shell does this work through COM, which belongs to a thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const alreadyInitialized = syscall.Errno(1)
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil || err == alreadyInitialized {
		defer windows.CoUninitialize()
	}

	info := shellExecuteInfo{
		mask:       seeMaskNoCloseProcess | seeMaskNoAsync | seeMaskFlagNoUI,
		hwnd:       ownWindowInFront(),
		verb:       verb,
		file:       file,
		parameters: parameters,
		show:       windows.SW_HIDE,
	}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, err := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		if err == windows.ERROR_CANCELLED {
			return 0, ErrCancelled
		}
		return 0, fmt.Errorf("could not start %s with administrator rights: %w", exe, err)
	}
	if info.process == 0 {
		return 0, fmt.Errorf("could not start %s with administrator rights: Windows returned no process", exe)
	}
	return info.process, nil
}

// ownWindowInFront is the window in front if it is go-sing's, so that Windows shows its prompt over it: a prompt
// without an owner may only flash in the taskbar. After a press of Start that is go-sing's window, and after a choice
// in the tray menu the hidden window of the tray icon, which the menu brings to the front to open. The window of
// another program gives the prompt no owner.
func ownWindowInFront() windows.Handle {
	window := windows.GetForegroundWindow()
	if window == 0 {
		return 0
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(window, &pid); err != nil || pid != windows.GetCurrentProcessId() {
		return 0
	}
	return windows.Handle(window)
}

//go:build windows

package e2e

import (
	"fmt"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type Window struct {
	Handle    uintptr `json:"handle"`
	PID       uint32  `json:"pid"`
	Class     string  `json:"class"`
	Title     string  `json:"title"`
	Visible   bool    `json:"visible"`
	Minimised bool    `json:"minimised"`
	// Enabled is only told for the controls in a window, see childWindows.
	Enabled bool `json:"enabled"`
}

type Point struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
}

var (
	enumMutex    sync.Mutex
	enumCallback uintptr
	enumResult   []Window

	childMutex    sync.Mutex
	childCallback uintptr
	childResult   []windows.HWND
)

func listWindows() []Window {
	enumMutex.Lock()
	defer enumMutex.Unlock()

	// A callback can never be released, so one is made and reused.
	if enumCallback == 0 {
		enumCallback = windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
			enumResult = append(enumResult, describeWindow(hwnd))
			return 1
		})
	}
	enumResult = nil
	windows.EnumWindows(enumCallback, nil)
	return enumResult
}

func describeWindow(hwnd windows.HWND) Window {
	window := Window{Handle: uintptr(hwnd), Visible: windows.IsWindowVisible(hwnd)}
	iconic, _, _ := procIsIconic.Call(uintptr(hwnd))
	window.Minimised = iconic != 0
	windows.GetWindowThreadProcessId(hwnd, &window.PID)

	class := make([]uint16, 256)
	if n, err := windows.GetClassName(hwnd, &class[0], int32(len(class))); err == nil {
		window.Class = windows.UTF16ToString(class[:n])
	}

	title := make([]uint16, 512)
	n, _, _ := procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
	window.Title = windows.UTF16ToString(title[:n])
	return window
}

// childWindows lists the controls in a window, and those in them, with their text as the control itself tells it:
// Windows keeps the text of a control in another process from GetWindowText.
func childWindows(parent uintptr) []Window {
	childMutex.Lock()
	if childCallback == 0 {
		childCallback = windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
			childResult = append(childResult, hwnd)
			return 1
		})
	}
	childResult = nil
	windows.EnumChildWindows(windows.HWND(parent), childCallback, nil)
	handles := childResult
	childMutex.Unlock()

	var found []Window
	for _, hwnd := range handles {
		window := describeWindow(hwnd)
		window.Title = controlText(uintptr(hwnd))
		enabled, _, _ := procIsWindowEnabled.Call(uintptr(hwnd))
		window.Enabled = enabled != 0
		found = append(found, window)
	}
	return found
}

func controlText(handle uintptr) string {
	var length uintptr
	if ret, _, _ := procSendMessageTimeoutW.Call(handle, wmGetTextLength, 0, 0, smtoAbortIfHung, 3000, uintptr(unsafe.Pointer(&length))); ret == 0 || length == 0 {
		return ""
	}
	length = min(length, 1<<20)
	text := make([]uint16, length+1)
	var copied uintptr
	if ret, _, _ := procSendMessageTimeoutW.Call(handle, wmGetText, length+1, uintptr(unsafe.Pointer(&text[0])), smtoAbortIfHung, 3000, uintptr(unsafe.Pointer(&copied))); ret == 0 {
		return ""
	}
	return windows.UTF16ToString(text[:min(copied, length)])
}

// pressButton tells the button's window that the button was clicked, as the button itself does when it is clicked
// with the mouse. That needs neither the mouse nor the window in front, which a window that just appeared may not be.
func pressButton(handle uintptr) error {
	parent, _, err := procGetParent.Call(handle)
	if parent == 0 {
		return fmt.Errorf("GetParent: %w", err)
	}
	id, _, _ := procGetDlgCtrlID.Call(handle)
	if ret, _, err := procPostMessageW.Call(parent, wmCommand, id&0xFFFF|bnClicked<<16, handle); ret == 0 {
		return fmt.Errorf("PostMessage(WM_COMMAND): %w", err)
	}
	return nil
}

func closeWindow(handle uintptr) error {
	if ret, _, err := procPostMessageW.Call(handle, wmClose, 0, 0); ret == 0 {
		return fmt.Errorf("PostMessage(WM_CLOSE): %w", err)
	}
	return nil
}

// The window's own minimise button sends this message, which ShowWindow would bypass.
func minimizeWindow(handle uintptr) error {
	if ret, _, err := procPostMessageW.Call(handle, wmSysCommand, scMinimize, 0); ret == 0 {
		return fmt.Errorf("PostMessage(WM_SYSCOMMAND): %w", err)
	}
	return nil
}

// Windows calls a window hung after five seconds however slow the machine is, so the window itself is asked, and given the caller's time.
func windowResponds(handle uintptr, timeout time.Duration) bool {
	var result uintptr
	ret, _, _ := procSendMessageTimeoutW.Call(handle, wmNull, 0, 0, smtoNormal,
		uintptr(timeout.Milliseconds()), uintptr(unsafe.Pointer(&result)))
	return ret != 0
}

func clientOrigin(handle uintptr) (Point, error) {
	var point Point
	if ret, _, err := procClientToScreen.Call(handle, uintptr(unsafe.Pointer(&point))); ret == 0 {
		return point, fmt.Errorf("ClientToScreen: %w", err)
	}
	return point, nil
}

type mouseInput struct {
	Type      uint32
	_         uint32
	Dx, Dy    int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	_         uint32
	ExtraInfo uintptr
}

// clickAt presses the left mouse button at a screen position, through the same
// input queue a physical mouse feeds.
func clickAt(handle uintptr, x, y int32) error {
	procSetForegroundWindow.Call(handle)
	if ret, _, err := procSetCursorPos.Call(uintptr(x), uintptr(y)); ret == 0 {
		return fmt.Errorf("SetCursorPos: %w", err)
	}
	time.Sleep(150 * time.Millisecond)
	for _, flags := range []uint32{mouseeventfLeftDown, mouseeventfLeftUp} {
		input := mouseInput{Flags: flags}
		ret, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(&input)), unsafe.Sizeof(input))
		if ret != 1 {
			return fmt.Errorf("SendInput: %w", err)
		}
		time.Sleep(80 * time.Millisecond)
	}
	return nil
}

func findWindow(parent uintptr, class string) uintptr {
	name, _ := windows.UTF16PtrFromString(class)
	if parent == 0 {
		handle, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(name)), 0)
		return handle
	}
	handle, _, _ := procFindWindowExW.Call(parent, 0, uintptr(unsafe.Pointer(name)), 0)
	return handle
}

// toolbarButton is TBBUTTON.
type toolbarButton struct {
	Bitmap  int32
	Command int32
	State   byte
	Style   byte
	_       [6]byte
	Data    uintptr
	String  uintptr
}

func windowAt(classes ...string) uintptr {
	var window uintptr
	for _, class := range classes {
		if window = findWindow(window, class); window == 0 {
			return 0
		}
	}
	return window
}

// Windows 10 shows an icon that is new to it for half a minute among the system's own before it joins the hidden ones, so three toolbars hold icons; Windows 11 has none that another program can read.
func trayIconOwners() (owners []uintptr, readable bool, err error) {
	shown := windowAt("Shell_TrayWnd", "TrayNotifyWnd", "SysPager", "ToolbarWindow32")
	if shown == 0 {
		return nil, false, nil
	}
	toolbars := []uintptr{shown}
	for _, other := range []uintptr{windowAt("Shell_TrayWnd", "TrayNotifyWnd", "ToolbarWindow32"), windowAt("NotifyIconOverflowWindow", "ToolbarWindow32")} {
		if other != 0 {
			toolbars = append(toolbars, other)
		}
	}

	// A toolbar hands a button out into memory of its own process, which is Explorer.
	var pid uint32
	windows.GetWindowThreadProcessId(windows.HWND(shown), &pid)
	explorer, err := windows.OpenProcess(windows.PROCESS_VM_OPERATION|windows.PROCESS_VM_READ|windows.PROCESS_VM_WRITE, false, pid)
	if err != nil {
		return nil, true, fmt.Errorf("open Explorer: %w", err)
	}
	defer windows.CloseHandle(explorer)
	var button toolbarButton
	remote, _, err := procVirtualAllocEx.Call(uintptr(explorer), 0, unsafe.Sizeof(button),
		windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
	if remote == 0 {
		return nil, true, fmt.Errorf("VirtualAllocEx: %w", err)
	}
	defer procVirtualFreeEx.Call(uintptr(explorer), remote, 0, windows.MEM_RELEASE)

	send := func(window uintptr, message uint32, wParam, lParam uintptr) uintptr {
		var result uintptr
		procSendMessageTimeoutW.Call(window, uintptr(message), wParam, lParam, smtoAbortIfHung, 5000, uintptr(unsafe.Pointer(&result)))
		return result
	}
	for _, toolbar := range toolbars {
		count := send(toolbar, tbButtonCount, 0, 0)
		for index := uintptr(0); index < count; index++ {
			if send(toolbar, tbGetButton, index, remote) == 0 {
				continue
			}
			if err := windows.ReadProcessMemory(explorer, remote, (*byte)(unsafe.Pointer(&button)), unsafe.Sizeof(button), nil); err != nil || button.Data == 0 {
				continue
			}
			// The button's data starts with the window that the icon belongs to.
			var owner uintptr
			if err := windows.ReadProcessMemory(explorer, button.Data, (*byte)(unsafe.Pointer(&owner)), unsafe.Sizeof(owner), nil); err == nil {
				owners = append(owners, owner)
			}
		}
	}
	return owners, true, nil
}

// notifyIconIdentifier is NOTIFYICONIDENTIFIER.
type notifyIconIdentifier struct {
	Size   uint32
	Window uintptr
	ID     uint32
	GUID   windows.GUID
}

// Windows answers for an icon wherever it shows it, but Windows 11 forgets the icon of a program that is gone, which is the one a test of Quit looks for.
func trayIconKnown(owner uintptr) bool {
	// 100 is the number that the toolkit gives its only icon.
	icon := notifyIconIdentifier{Window: owner, ID: 100}
	icon.Size = uint32(unsafe.Sizeof(icon))
	var place [4]int32
	result, _, _ := procShellNotifyIconGetRect.Call(uintptr(unsafe.Pointer(&icon)), uintptr(unsafe.Pointer(&place)))
	return int32(result) >= 0
}

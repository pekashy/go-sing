//go:build windows

package e2e

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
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

type Process struct {
	PID      uint32 `json:"pid"`
	Parent   uint32 `json:"parent"`
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	Elevated bool   `json:"elevated"`
}

type Window struct {
	Handle    uintptr `json:"handle"`
	PID       uint32  `json:"pid"`
	Class     string  `json:"class"`
	Title     string  `json:"title"`
	Visible   bool    `json:"visible"`
	Minimised bool    `json:"minimised"`
}

type Point struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
}

type SpawnRequest struct {
	Exe    string            `json:"exe"`
	Args   []string          `json:"args"`
	Dir    string            `json:"dir"`
	Env    map[string]string `json:"env"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	// NoWindow keeps a console program from opening a console window.
	NoWindow bool `json:"no_window"`
}

type WaitResult struct {
	Exited bool `json:"exited"`
	Code   int  `json:"code"`
}

func listProcesses() ([]Process, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var processes []Process
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		process := Process{
			PID:    entry.ProcessID,
			Parent: entry.ParentProcessID,
			Name:   windows.UTF16ToString(entry.ExeFile[:]),
		}
		process.Path, process.Elevated = processDetails(entry.ProcessID)
		processes = append(processes, process)
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	return processes, nil
}

func processDetails(pid uint32) (path string, elevated bool) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(handle)

	buffer := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buffer))
	if windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size) == nil {
		path = windows.UTF16ToString(buffer[:size])
	}

	var token windows.Token
	if windows.OpenProcessToken(handle, windows.TOKEN_QUERY, &token) == nil {
		elevated = token.IsElevated()
		token.Close()
	}
	return path, elevated
}

var (
	enumMutex    sync.Mutex
	enumCallback uintptr
	enumResult   []Window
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

func closeWindow(handle uintptr) error {
	if ret, _, err := procPostMessageW.Call(handle, wmClose, 0, 0); ret == 0 {
		return fmt.Errorf("PostMessage(WM_CLOSE): %w", err)
	}
	return nil
}

// minimizeWindow does what a click on the window's minimise button does.
func minimizeWindow(handle uintptr) error {
	if ret, _, err := procPostMessageW.Call(handle, wmSysCommand, scMinimize, 0); ret == 0 {
		return fmt.Errorf("PostMessage(WM_SYSCOMMAND): %w", err)
	}
	return nil
}

// windowResponds tells whether the window's thread still takes messages; a window
// that does not is the one Windows greys out as "Not responding".
func windowResponds(handle uintptr, timeout time.Duration) bool {
	var result uintptr
	ret, _, _ := procSendMessageTimeoutW.Call(handle, wmNull, 0, 0, smtoAbortIfHung,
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

func killProcess(pid uint32) error {
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil // already gone
		}
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(handle)
	if err := windows.TerminateProcess(handle, 1); err != nil && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("terminate process %d: %w", pid, err)
	}
	return nil
}

func isElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// runElevated starts a program with the "runas" verb, which is how Explorer's
// "Run as administrator" starts it.
func runElevated(exe, args, dir string) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	exePtr, _ := windows.UTF16PtrFromString(exe)
	argsPtr, _ := windows.UTF16PtrFromString(args)
	dirPtr, _ := windows.UTF16PtrFromString(dir)
	return windows.ShellExecute(0, verb, exePtr, argsPtr, dirPtr, windows.SW_HIDE)
}

const uacPolicyKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`

// setConsentPrompt switches between Windows' default (ask before elevating) and
// the silent elevation the test VM normally runs with.
func setConsentPrompt(prompt bool) error {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, uacPolicyKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open UAC policy: %w", err)
	}
	defer key.Close()

	value := uint32(0)
	if prompt {
		value = 5
	}
	return key.SetDWordValue("ConsentPromptBehaviorAdmin", value)
}

func consentPromptEnabled() (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, uacPolicyKey, registry.QUERY_VALUE)
	if err != nil {
		return false, fmt.Errorf("open UAC policy: %w", err)
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue("ConsentPromptBehaviorAdmin")
	if err != nil {
		return false, err
	}
	return value != 0, nil
}

// hiddenCommand is exec.Command for console tools: this program has no console of
// its own, and without the flag every such tool would flash a console window.
func hiddenCommand(exe string, args ...string) *exec.Cmd {
	command := exec.Command(exe, args...)
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return command
}

type spawned struct {
	command *exec.Cmd
	done    chan struct{}
	code    int
}

type processTable struct {
	mutex     sync.Mutex
	processes map[uint32]*spawned
}

func (table *processTable) spawn(request SpawnRequest) (uint32, error) {
	command := exec.Command(request.Exe, request.Args...)
	command.Dir = request.Dir
	command.Env = os.Environ()
	for name, value := range request.Env {
		command.Env = append(command.Env, name+"="+value)
	}
	if request.NoWindow {
		command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	}

	var files []*os.File
	closeFiles := func() {
		for _, file := range files {
			file.Close()
		}
	}
	open := func(path string) (*os.File, error) {
		if path == "" {
			return nil, nil
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err == nil {
			files = append(files, file)
		}
		return file, err
	}
	stdout, err := open(request.Stdout)
	if err != nil {
		return 0, err
	}
	stderr, err := open(request.Stderr)
	if err != nil {
		closeFiles()
		return 0, err
	}
	if stdout != nil {
		command.Stdout = stdout
	}
	if stderr != nil {
		command.Stderr = stderr
	}

	if err := command.Start(); err != nil {
		closeFiles()
		return 0, fmt.Errorf("start %s: %w", request.Exe, err)
	}
	closeFiles()

	entry := &spawned{command: command, done: make(chan struct{})}
	pid := uint32(command.Process.Pid)
	table.mutex.Lock()
	if table.processes == nil {
		table.processes = map[uint32]*spawned{}
	}
	table.processes[pid] = entry
	table.mutex.Unlock()

	go func() {
		err := command.Wait()
		entry.code = command.ProcessState.ExitCode()
		if err != nil && entry.code == 0 {
			entry.code = -1
		}
		close(entry.done)
	}()
	return pid, nil
}

func (table *processTable) wait(pid uint32, timeout time.Duration) (WaitResult, error) {
	table.mutex.Lock()
	entry := table.processes[pid]
	table.mutex.Unlock()
	if entry == nil {
		return WaitResult{}, fmt.Errorf("process %d was not started here", pid)
	}
	select {
	case <-entry.done:
	case <-time.After(timeout):
		// With both ready, select picks either: a process that has ended must not pass for one that runs.
		select {
		case <-entry.done:
		default:
			return WaitResult{}, nil
		}
	}
	return WaitResult{Exited: true, Code: entry.code}, nil
}

func runTool(exe string, args ...string) (string, error) {
	output, err := hiddenCommand(exe, args...).CombinedOutput()
	return strings.TrimSpace(string(output)), err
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

// trayIconOwners lists the windows whose icons the notification area holds, the
// hidden ones too. Windows 10 keeps the icons in two toolbars that a program can
// read; where there are no such toolbars, readable is false.
func trayIconOwners() (owners []uintptr, readable bool, err error) {
	shown := findWindow(findWindow(findWindow(findWindow(0, "Shell_TrayWnd"), "TrayNotifyWnd"), "SysPager"), "ToolbarWindow32")
	if shown == 0 {
		return nil, false, nil
	}
	toolbars := []uintptr{shown}
	if hidden := findWindow(findWindow(0, "NotifyIconOverflowWindow"), "ToolbarWindow32"); hidden != 0 {
		toolbars = append(toolbars, hidden)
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

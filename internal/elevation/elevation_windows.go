package elevation

import (
	"errors"
	"fmt"
	"go-sing/config"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32                = syscall.NewLazyDLL("advapi32.dll")
	shell32                 = syscall.NewLazyDLL("shell32.dll")
	procGetTokenInformation = advapi32.NewProc("GetTokenInformation")
	procShellExecuteW       = shell32.NewProc("ShellExecuteW")
)

const (
	TOKEN_QUERY            = 0x0008
	TokenElevationType     = 18
	TokenElevationTypeFull = 2
	SW_HIDE                = 0
	SW_SHOW                = 5
)

func rootify(p string) string {
	if len(p) == 2 && p[1] == ':' {
		return p + `\`
	}
	return p
}

func IsGoSingElevated() bool {
	handle, err := syscall.GetCurrentProcess()
	if err != nil {
		return false
	}

	var token syscall.Token
	err = syscall.OpenProcessToken(handle, TOKEN_QUERY, &token)
	if err != nil {
		return false
	}
	defer token.Close()

	var elevationType uint32
	var returnedLen uint32

	ret, _, _ := procGetTokenInformation.Call(
		uintptr(token),
		uintptr(TokenElevationType),
		uintptr(unsafe.Pointer(&elevationType)),
		uintptr(unsafe.Sizeof(elevationType)),
		uintptr(unsafe.Pointer(&returnedLen)),
	)

	return ret != 0 && elevationType == TokenElevationTypeFull
}

func RunElevated(program string, args string, workingDir string, showWindow bool) error {
	if workingDir == "" {
		workingDir, _ = os.Getwd()
	}

	var show int32 = SW_HIDE
	if showWindow {
		show = SW_SHOW
	}

	programPtr, err := syscall.UTF16PtrFromString(program)
	if err != nil {
		return fmt.Errorf("failed to convert program path: %w", err)
	}

	argsPtr, err := syscall.UTF16PtrFromString(args)
	if err != nil {
		return fmt.Errorf("failed to convert arguments: %w", err)
	}

	workingDirPtr, err := syscall.UTF16PtrFromString(workingDir)
	if err != nil {
		return fmt.Errorf("failed to convert working directory: %w", err)
	}

	verbPtr, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return fmt.Errorf("failed to convert verb: %w", err)
	}

	ret, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(programPtr)),
		uintptr(unsafe.Pointer(argsPtr)),
		uintptr(unsafe.Pointer(workingDirPtr)),
		uintptr(show),
	)

	if ret <= 32 {

		switch ret {
		case 5:
			return fmt.Errorf("access denied - UAC prompt may have been cancelled")
		case 8:
			return fmt.Errorf("insufficient memory")
		case 31:
			return fmt.Errorf("no application associated with file")
		default:
			return fmt.Errorf("ShellExecute failed with code: %d", ret)
		}
	}

	return nil
}

func LaunchSingBoxElevated(appDir string) error {
	dataDir := filepath.Join(appDir, config.GoSingDataDir)
	singBoxPath := filepath.Join(dataDir, config.SingBoxExeName)
	configPath := filepath.Join(dataDir, config.SingBoxConfigFile)
	logsDir := filepath.Join(dataDir, config.SingBoxLogDir)
	logFilePath := filepath.Join(logsDir, config.SingBoxLogFile)

	if _, err := os.Stat(singBoxPath); os.IsNotExist(err) {
		return fmt.Errorf("sing-box.exe not found at: %s", singBoxPath)
	}

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return fmt.Errorf("config.json not found at: %s", configPath)
	}

	if err := os.MkdirAll(logsDir, 0755); err != nil {
		return fmt.Errorf("failed to create logs directory: %w", err)
	}

	if err := os.WriteFile(logFilePath, []byte(""), 0644); err != nil {
		return fmt.Errorf("failed to create log file: %w", err)
	}

	cmdArgs := fmt.Sprintf("/C \"\"%s\" run -c \"%s\" -D \"%s\" > \"%s\" 2>&1\"",
		singBoxPath, configPath, rootify(appDir), logFilePath)

	return RunElevated("cmd.exe", cmdArgs, appDir, false)
}

func KillSingBoxProcessElevated() error {

	args := fmt.Sprintf("/C taskkill /F /IM %s", config.SingBoxExeName)
	return RunElevated("cmd.exe", args, "", false)
}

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

// StartElevated starts a program with administrator rights and without a window,
// after Windows has asked the user; the caller closes the process handle it gets.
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

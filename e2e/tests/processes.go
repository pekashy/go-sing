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
)

type Process struct {
	PID      uint32 `json:"pid"`
	Parent   uint32 `json:"parent"`
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	Elevated bool   `json:"elevated"`
	// User is who runs it, as Windows names users, if the one who asks may see that.
	User string `json:"user,omitempty"`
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
	processes, err := processEntries()
	for index := range processes {
		processes[index].Path, processes[index].Elevated, processes[index].User = processDetails(processes[index].PID)
	}
	return processes, err
}

// processEntries leaves out what only a handle to each process tells, which makes it cheap enough to call many times a second.
func processEntries() ([]Process, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var processes []Process
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		processes = append(processes, Process{
			PID:    entry.ProcessID,
			Parent: entry.ParentProcessID,
			Name:   windows.UTF16ToString(entry.ExeFile[:]),
		})
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	return processes, nil
}

func processDetails(pid uint32) (path string, elevated bool, user string) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false, ""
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
		if owner, err := token.GetTokenUser(); err == nil {
			user = owner.User.Sid.String()
		}
		token.Close()
	}
	return path, elevated, user
}

// enableDebugPrivilege lets an administrator's process open the processes of every user, which Windows otherwise
// keeps closed to it.
func enableDebugPrivilege() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	name, err := windows.UTF16PtrFromString("SeDebugPrivilege")
	if err != nil {
		return err
	}
	var privilege windows.LUID
	if err := windows.LookupPrivilegeValue(nil, name, &privilege); err != nil {
		return err
	}
	wanted := windows.Tokenprivileges{
		PrivilegeCount: 1,
		Privileges:     [1]windows.LUIDAndAttributes{{Luid: privilege, Attributes: windows.SE_PRIVILEGE_ENABLED}},
	}
	return windows.AdjustTokenPrivileges(token, false, &wanted, 0, nil, nil)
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

// adopt lets wait follow a process that another program started, as one that go-sing's installer started.
func (table *processTable) adopt(pid uint32) error {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	entry := &spawned{done: make(chan struct{})}
	table.mutex.Lock()
	if table.processes == nil {
		table.processes = map[uint32]*spawned{}
	}
	if _, known := table.processes[pid]; known {
		table.mutex.Unlock()
		windows.CloseHandle(handle)
		return nil
	}
	table.processes[pid] = entry
	table.mutex.Unlock()

	go func() {
		defer windows.CloseHandle(handle)
		windows.WaitForSingleObject(handle, windows.INFINITE)
		var code uint32
		if windows.GetExitCodeProcess(handle, &code) != nil {
			code = ^uint32(0)
		}
		entry.code = int(int32(code))
		close(entry.done)
	}()
	return nil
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

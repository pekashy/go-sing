//go:build windows

package supervisor

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole = kernel32.NewProc("AttachConsole")
	procFreeConsole   = kernel32.NewProc("FreeConsole")
)

type child struct {
	cmd    *exec.Cmd
	pid    int
	output *os.File
	exited chan struct{}
	code   int
	// untied is why sing-box would outlive a supervisor that is ended by force.
	untied error
}

func startSingBox(exe, configPath, dir string) (*child, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "run", "-c", configPath, "-D", dir)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = write, write
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
		// A group of its own is what lets interrupt reach sing-box and nobody else.
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}
	err = cmd.Start()
	write.Close()
	if err != nil {
		read.Close()
		return nil, fmt.Errorf("failed to start sing-box: %w", err)
	}

	c := &child{cmd: cmd, pid: cmd.Process.Pid, output: read, exited: make(chan struct{})}
	c.untied = endWithThisProcess(c.pid)
	go func() {
		cmd.Wait()
		c.code = cmd.ProcessState.ExitCode()
		close(c.exited)
	}()
	return c, nil
}

// endWithThisProcess puts the process into a job that Windows ends when its last handle closes, which is when this process ends, however that happens.
func endWithThisProcess(pid int) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return err
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		windows.CloseHandle(job)
		return err
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		windows.CloseHandle(job)
		return err
	}
	return nil
}

// interrupt asks sing-box to shut down as Ctrl+Break would, for which this
// process joins the windowless console of sing-box for a moment.
func (c *child) interrupt() error {
	procFreeConsole.Call()
	if ok, _, err := procAttachConsole.Call(uintptr(c.pid)); ok == 0 {
		return fmt.Errorf("AttachConsole: %w", err)
	}
	defer procFreeConsole.Call()
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(c.pid))
}

func (c *child) kill() {
	c.cmd.Process.Kill()
}

// endStrays ends the processes that run from our own sing-box.exe: one that an
// earlier go-sing left behind holds the network device that the new one needs.
func endStrays(exe string) {
	ours, err := os.Stat(exe)
	if err != nil {
		return
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(exe)) {
			endIfRunsFrom(entry.ProcessID, ours)
		}
	}
}

func endIfRunsFrom(pid uint32, file os.FileInfo) {
	process, err := windows.OpenProcess(
		windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(process)

	image := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(image))
	if windows.QueryFullProcessImageName(process, 0, &image[0], &size) != nil {
		return
	}
	// The same file can go by several paths: a mapped drive, a short name, a link.
	if running, err := os.Stat(windows.UTF16ToString(image[:size])); err != nil || !os.SameFile(file, running) {
		return
	}
	windows.TerminateProcess(process, 1)
	windows.WaitForSingleObject(process, 5000)
}

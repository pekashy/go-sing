//go:build windows

package supervisor

import (
	"fmt"
	"go-sing/config"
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

// endStrays ends the sing-boxes that a go-sing started, here or in another folder: only one of them can hold
// the network device of the users' config, and the user has just asked for this go-sing's own.
func endStrays(exe string) []Running {
	if _, err := os.Stat(exe); err != nil {
		return nil
	}
	var ended []Running
	eachGoSingSingBox(exe, windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, func(process windows.Handle, running Running) {
		if windows.TerminateProcess(process, 1) == nil {
			windows.WaitForSingleObject(process, 5000)
			ended = append(ended, running)
		}
	})
	return ended
}

// strayRoot keeps endStrays inside one folder when it is set: the supervisor's tests set it to their own, so that they
// cannot end the VPN of the machine that they run on.
var strayRoot string

// GoSingSingBoxes serves go-sing's window, which shows the VPN as stopped while one of these may carry all traffic.
func GoSingSingBoxes(exe string) []Running {
	var found []Running
	eachGoSingSingBox(exe, 0, func(_ windows.Handle, running Running) { found = append(found, running) })
	return found
}

// eachGoSingSingBox checks each process's file on the handle that visit gets, so that a process number that
// Windows has given out again in the meantime cannot lead to another process.
func eachGoSingSingBox(exe string, rights uint32, visit func(windows.Handle, Running)) {
	ours, _ := os.Stat(exe)
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(exe)) {
			continue
		}
		process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|rights, false, entry.ProcessID)
		if err != nil {
			continue
		}
		if path, ok := startedByGoSing(process, ours); ok && within(path, strayRoot) {
			visit(process, Running{PID: entry.ProcessID, Path: path})
		}
		windows.CloseHandle(process)
	}
}

func within(path, root string) bool {
	if root == "" {
		return true
	}
	rel, err := filepath.Rel(longPath(root), longPath(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// longPath spells out short names, by which the temporary folder can go.
func longPath(path string) string {
	short, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	long := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(short, &long[0], uint32(len(long)))
	if err != nil || n == 0 || int(n) > len(long) {
		return path
	}
	return windows.UTF16ToString(long[:n])
}

func startedByGoSing(process windows.Handle, ours os.FileInfo) (string, bool) {
	image := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(image))
	if windows.QueryFullProcessImageName(process, 0, &image[0], &size) != nil {
		return "", false
	}
	path := windows.UTF16ToString(image[:size])
	if strings.EqualFold(filepath.Base(filepath.Dir(path)), config.GoSingDataDir) {
		return path, true
	}
	// The same file can go by several paths: a mapped drive, a short name, a link.
	running, err := os.Stat(path)
	return path, err == nil && ours != nil && os.SameFile(ours, running)
}

//go:build windows

package setup

import (
	"fmt"
	"go-sing/config"
	"go-sing/internal/elevation"
	"go-sing/internal/layout"
	"go-sing/internal/supervisor"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// endWait is how long Windows gets to end a process.
	endWait = 5 * time.Second
	// maxJournal keeps the installer's log small on a PC where go-sing is installed again and again.
	maxJournal = 1 << 20
)

// supervisorGrace is how long the process that runs sing-box gets to shut sing-box down in order once its window is
// gone: the time that it gives sing-box, and a margin.
var supervisorGrace = 12 * time.Second

var procWTSEnumerateProcesses = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSEnumerateProcessesW")

// Main returns the exit code, which is all that the installer hears; the rest is in setup.log.
func Main(args []string) int {
	if len(args) != 1 || (args[0] != prepare && args[0] != uninstall) {
		return exitUsage
	}
	if !elevation.IsElevated() {
		return exitNotElevated
	}
	// Without it, Windows keeps the processes of other users closed to an administrator.
	debugErr := enableDebugPrivilege()

	if args[0] == uninstall {
		return runUninstall(debugErr)
	}
	return runPrepare(debugErr)
}

func runPrepare(debugErr error) int {
	dir, err := layout.EnsureAdminDir()
	if err != nil {
		return exitNoFolder
	}
	log := openJournal(dir.SetupLog())
	defer log.close()
	log.say("Preparing to install go-sing %s", versionLine())
	if debugErr != nil {
		log.say("Windows did not let go-sing look at other users' processes: %v", debugErr)
	}

	stopped, left := stopGoSings(log, func(string) bool { return true })
	if err := noteOlder(dir, stopped); err != nil {
		// The new go-sing works without the note; its user enters the subscription again.
		log.say("The note about the go-sings that were stopped could not be written: %v", err)
	}
	if left > 0 {
		log.say("%d processes of go-sing could not be stopped", left)
		return exitStillRunning
	}
	log.say("Done")
	return exitDone
}

func runUninstall(debugErr error) int {
	exe, err := os.Executable()
	if err != nil {
		return exitFailed
	}
	own, err := os.Stat(filepath.Dir(exe))
	if err != nil {
		return exitFailed
	}
	// A folder that is not go-sing's own gets no log, and stays.
	var log *journal
	if dir, err := layout.TrustedAdminDir(); err == nil {
		log = openJournal(dir.SetupLog())
	}
	log.say("Uninstalling go-sing %s", versionLine())
	if debugErr != nil {
		log.say("Windows did not let go-sing look at other users' processes: %v", debugErr)
	}

	// A go-sing in another folder is not what is being uninstalled.
	_, left := stopGoSings(log, func(program string) bool {
		folder, err := os.Stat(filepath.Dir(program))
		return err == nil && os.SameFile(own, folder)
	})
	if left > 0 {
		log.say("%d processes of go-sing could not be stopped", left)
		log.close()
		return exitStillRunning
	}
	if err := layout.RemoveUserFiles(config.IsOwnFile); err != nil {
		log.say("The settings of the user who uninstalls stay: %v", err)
	}
	log.close()
	if err := layout.RemoveAdminDir(); err != nil {
		return exitFailed
	}
	return exitDone
}

func versionLine() string {
	exe, _ := os.Executable()
	return "(" + exe + ")"
}

// journal is setup.log; a journal that could not be opened takes the lines and keeps none.
type journal struct {
	file *os.File
}

func openJournal(path string) *journal {
	if info, err := os.Lstat(path); err == nil && info.Size() > maxJournal {
		os.Remove(path)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil
	}
	return &journal{file: file}
}

func (j *journal) say(format string, arguments ...any) {
	if j == nil || j.file == nil {
		return
	}
	fmt.Fprintf(j.file, "%s %s\r\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, arguments...))
}

func (j *journal) close() {
	if j == nil || j.file == nil {
		return
	}
	j.file.Close()
	j.file = nil
}

// process is one that runs a program of go-sing's. The handle is on the process that the program was read from, so
// that a process number that Windows has given out again cannot lead to another process.
type process struct {
	pid     uint32
	handle  windows.Handle
	program string
	// installed is true for the go-sing that an installer put in place, whose settings are not beside its program.
	installed bool
	// supervisor is true for the process that runs sing-box for a window.
	supervisor bool
}

func (p process) String() string {
	return fmt.Sprintf("%s (pid %d)", p.program, p.pid)
}

func (p process) gone(wait time.Duration) bool {
	state, _ := windows.WaitForSingleObject(p.handle, uint32(wait/time.Millisecond))
	return state == windows.WAIT_OBJECT_0
}

func (p process) end() error {
	if err := windows.TerminateProcess(p.handle, 1); err != nil && !p.gone(0) {
		return err
	}
	if !p.gone(endWait) {
		return fmt.Errorf("it did not end within %v", endWait)
	}
	return nil
}

// stopGoSings ends the go-sings that wanted lets through, and what they started. It returns the programs and users of
// the windows that no installer had put in place, and how many processes are still there.
func stopGoSings(log *journal, wanted func(program string) bool) (stopped []config.OlderGoSing, left int) {
	goSings := processes(config.GoSingExeName, isGoSing, wanted)
	defer closeAll(goSings)

	var supervisors []process
	users := userNames{}
	for _, found := range goSings {
		if found.supervisor {
			supervisors = append(supervisors, found)
			continue
		}
		user := users.of(found)
		if err := found.end(); err != nil {
			log.say("Could not stop %v: %v", found, err)
			left++
			continue
		}
		log.say("Stopped %v of the user %s", found, user)
		if !found.installed {
			stopped = append(stopped, config.OlderGoSing{Program: found.program, User: user})
		}
	}

	// A process that runs sing-box shuts it down in order when its window is gone, which leaves the network as it was.
	deadline := time.Now().Add(supervisorGrace)
	for _, found := range supervisors {
		if found.gone(time.Until(deadline)) {
			log.say("%v shut its sing-box down", found)
			continue
		}
		if err := found.end(); err != nil {
			log.say("Could not stop %v: %v", found, err)
			left++
			continue
		}
		log.say("Stopped %v, which had not ended by itself", found)
	}

	// What is left are the sing-boxes that nothing looks after: go-sing 1.1 starts sing-box and leaves it to itself.
	singBoxes := processes(config.SingBoxExeName, isGoSingSingBox, wanted)
	defer closeAll(singBoxes)
	for _, found := range singBoxes {
		if err := found.end(); err != nil {
			log.say("Could not stop %v: %v", found, err)
			left++
			continue
		}
		log.say("Stopped %v", found)
	}
	return stopped, left
}

func closeAll(found []process) {
	for _, one := range found {
		windows.CloseHandle(one.handle)
	}
}

// isGoSing tells a go-sing by what is beside its program: the installer's marker, or the data folder that every
// go-sing without an installer keeps there.
func isGoSing(program string) (installed, ok bool) {
	dir := filepath.Dir(program)
	if layout.In(dir).Installed {
		return true, true
	}
	info, err := os.Stat(filepath.Join(dir, config.GoSingDataDir))
	return false, err == nil && info.IsDir()
}

// isGoSingSingBox tells the sing-boxes that a go-sing started from the user's own, which are in other folders.
func isGoSingSingBox(program string) (installed, ok bool) {
	dir := filepath.Dir(program)
	if layout.In(dir).Installed {
		return true, true
	}
	return false, strings.EqualFold(filepath.Base(dir), config.GoSingDataDir)
}

// processes returns the running processes of the programs with that name that are go-sing's and wanted, but for
// this process. The caller closes their handles.
func processes(name string, tell func(program string) (installed, ok bool), wanted func(string) bool) []process {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)

	var found []process
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == windows.GetCurrentProcessId() || !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), name) {
			continue
		}
		handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE,
			false, entry.ProcessID)
		if err != nil {
			continue
		}
		one := process{pid: entry.ProcessID, handle: handle}
		one.program, err = programOf(handle)
		if err == nil && wanted(one.program) && !one.gone(0) {
			var ok bool
			if one.installed, ok = tell(one.program); ok {
				one.supervisor = isSupervisor(handle)
				found = append(found, one)
				continue
			}
		}
		windows.CloseHandle(handle)
	}
	return found
}

func programOf(handle windows.Handle) (string, error) {
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(handle, 0, &name[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(name[:size]), nil
}

// isSupervisor reads how the process was started. A process that does not tell counts as a window, which is ended at
// once: Windows then ends the sing-box of a supervisor with it.
func isSupervisor(handle windows.Handle) bool {
	var size uint32
	// The first call tells how much room the answer takes.
	windows.NtQueryInformationProcess(handle, windows.ProcessCommandLineInformation, nil, 0, &size)
	if size < uint32(unsafe.Sizeof(windows.NTUnicodeString{})) || size > 1<<20 {
		return false
	}
	// Words, so that the text's header lies as Windows wants it.
	room := make([]uint64, (size+7)/8)
	if err := windows.NtQueryInformationProcess(handle, windows.ProcessCommandLineInformation, unsafe.Pointer(&room[0]), size, &size); err != nil {
		return false
	}
	arguments, err := windows.DecomposeCommandLine((*windows.NTUnicodeString)(unsafe.Pointer(&room[0])).String())
	return err == nil && len(arguments) > 1 && arguments[1] == supervisor.Command
}

// userNames finds the users of processes. Windows may keep the user of another user's process even from an
// administrator who asks the process; its list of all processes names them.
type userNames struct {
	listed map[uint32]string
}

// of is for a process whose handle is open, so that its number is still its own when the list is read.
func (u *userNames) of(found process) string {
	if user := layout.UserOfProcess(found.handle); user != "" {
		return user
	}
	if u.listed == nil {
		u.listed = listedUsers()
	}
	return u.listed[found.pid]
}

// processInfo is WTS_PROCESS_INFOW.
type processInfo struct {
	sessionID   uint32
	processID   uint32
	processName *uint16
	userSID     *windows.SID
}

func listedUsers() map[uint32]string {
	users := map[uint32]string{}
	if procWTSEnumerateProcesses.Find() != nil {
		return users
	}
	var first *processInfo
	var count uint32
	if ok, _, _ := procWTSEnumerateProcesses.Call(0, 0, 1, uintptr(unsafe.Pointer(&first)), uintptr(unsafe.Pointer(&count))); ok == 0 || first == nil {
		return users
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(first)))
	for _, info := range unsafe.Slice(first, count) {
		if info.userSID != nil {
			users[info.processID] = info.userSID.String()
		}
	}
	return users
}

// noteOlder adds the go-sings that were stopped to the note for go-sing's window.
func noteOlder(dir layout.AdminDir, stopped []config.OlderGoSing) error {
	if len(stopped) == 0 {
		return nil
	}
	// A note that cannot be read is replaced: the folder is the administrators', so nobody else wrote it.
	existing, _ := os.ReadFile(dir.Older())
	note := config.ParseOlderNote(existing)
	for _, older := range stopped {
		if older.User != "" {
			note.Add(older.Program, older.User)
		}
	}
	return layout.WriteForUsers(dir.Older(), note.Encode())
}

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

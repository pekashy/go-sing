//go:build windows

package setup

import (
	"bytes"
	"fmt"
	"go-sing/config"
	"go-sing/internal/elevation"
	"go-sing/internal/layout"
	"go-sing/internal/supervisor"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The test program also plays the processes that the installer stops: under the names go-sing.exe and sing-box.exe it
// only waits to be ended.
func TestMain(m *testing.M) {
	if exe, err := os.Executable(); err == nil {
		switch strings.ToLower(filepath.Base(exe)) {
		case strings.ToLower(config.GoSingExeName), strings.ToLower(config.SingBoxExeName):
			if len(os.Args) > 2 && os.Args[1] == supervisor.Command && os.Args[2] == "ends-by-itself" {
				// As a supervisor does once its window is gone and sing-box has shut down.
				time.Sleep(time.Second)
				os.Exit(0)
			}
			time.Sleep(5 * time.Minute)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

type cast struct {
	t    *testing.T
	root string
}

// place puts the test program at the path, and beside it what tells a go-sing.
func (c *cast) place(path string) string {
	c.t.Helper()
	self, err := os.Executable()
	if err != nil {
		c.t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		c.t.Fatal(err)
	}
	path = filepath.Join(c.root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(path, program, 0755); err != nil {
		c.t.Fatal(err)
	}
	return path
}

func (c *cast) run(program string, arguments ...string) *exec.Cmd {
	c.t.Helper()
	cmd := exec.Command(program, arguments...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	return cmd
}

// within keeps the test to the processes that it started: the machine that it runs on may have a go-sing of its own.
func (c *cast) within(program string) bool {
	rel, err := filepath.Rel(longName(c.root), longName(program))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, `..\`)
}

func longName(path string) string {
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

func alive(cmd *exec.Cmd) bool {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	state, _ := windows.WaitForSingleObject(process, 0)
	return state == uint32(windows.WAIT_TIMEOUT)
}

func TestInstallerStopsEveryGoSingAndNotesThoseWithoutAnInstaller(t *testing.T) {
	usual := supervisorGrace
	supervisorGrace = 4 * time.Second
	t.Cleanup(func() { supervisorGrace = usual })
	c := &cast{t: t, root: t.TempDir()}

	// A go-sing as 1.2 and earlier are: the data folder beside the program, and sing-box.exe in it.
	portable := c.place(`Downloads\go-sing.exe`)
	portableSingBox := c.place(`Downloads\go-sing-data\sing-box.exe`)
	// A go-sing that an installer put in place.
	installed := c.place(`Program Files\go-sing\go-sing.exe`)
	installedSingBox := c.place(`Program Files\go-sing\sing-box.exe`)
	if err := os.WriteFile(filepath.Join(filepath.Dir(installed), layout.Marker), nil, 0644); err != nil {
		t.Fatal(err)
	}
	// Programs of the same names that are nobody's go-sing.
	otherGoSing := c.place(`tools\go-sing.exe`)
	otherSingBox := c.place(`tools\sing-box.exe`)

	window := c.run(portable)
	stubborn := c.run(portable, supervisor.Command, "127.0.0.1:1", "token")
	orderly := c.run(portable, supervisor.Command, "ends-by-itself")
	leftAlone := c.run(portableSingBox, "run", "-c", "config.json")
	installedWindow := c.run(installed)
	installedSupervisor := c.run(installed, supervisor.Command, "ends-by-itself")
	installedBox := c.run(installedSingBox, "run")
	unrelated := []*exec.Cmd{c.run(otherGoSing), c.run(otherSingBox, "run")}

	began := time.Now()
	stopped, left := stopGoSings(nil, c.within)
	took := time.Since(began)
	if left != 0 {
		t.Errorf("%d processes count as still there", left)
	}
	for name, cmd := range map[string]*exec.Cmd{
		"the window of the go-sing without an installer": window,
		"its supervisor that does not end by itself":     stubborn,
		"its supervisor that ends by itself":             orderly,
		"its sing-box that nothing looks after":          leftAlone,
		"the window of the installed go-sing":            installedWindow,
		"the installed go-sing's supervisor":             installedSupervisor,
		"the installed go-sing's sing-box":               installedBox,
	} {
		if alive(cmd) {
			t.Errorf("%s still runs (pid %d)", name, cmd.Process.Pid)
		}
	}
	for _, cmd := range unrelated {
		if !alive(cmd) {
			t.Errorf("a program that is not go-sing's was ended: %s", cmd.Path)
		}
	}
	// The supervisors get their time to shut sing-box down, and no more than that.
	if took < time.Second || took > supervisorGrace+3*endWait {
		t.Errorf("stopping took %v", took)
	}

	// Only the window of a go-sing without an installer has settings to take over, and only once.
	if len(stopped) != 1 {
		t.Fatalf("noted %+v, want the one go-sing without an installer", stopped)
	}
	if !strings.EqualFold(longName(stopped[0].Program), longName(portable)) {
		t.Errorf("the note names %s, want %s", stopped[0].Program, portable)
	}
	if stopped[0].User == "" || stopped[0].User != layout.CurrentUser() {
		t.Errorf("the note names the user %q, want %q", stopped[0].User, layout.CurrentUser())
	}
}

// closeToAll leaves everybody the right to ask about the process and to wait for its end, and nobody the right to
// end it, as Windows does with some processes for an administrator who may not look into programs.
func (c *cast) closeToAll(cmd *exec.Cmd) {
	c.t.Helper()
	// With the privilege, which the program that starts the tests may have switched on, Windows opens every process.
	if err := adjustDebugPrivilege(0); err != nil && err != windows.ERROR_NOT_ALL_ASSIGNED {
		c.t.Fatal(err)
	}
	handle, err := windows.OpenProcess(windows.WRITE_DAC, false, uint32(cmd.Process.Pid))
	if err != nil {
		c.t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	descriptor, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;%#x;;;WD)", windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE))
	if err != nil {
		c.t.Fatal(err)
	}
	permissions, _, err := descriptor.DACL()
	if err != nil {
		c.t.Fatal(err)
	}
	if err := windows.SetSecurityInfo(handle, windows.SE_KERNEL_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, permissions, nil); err != nil {
		c.t.Fatal(err)
	}
	if again, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
		windows.CloseHandle(again)
		c.t.Fatalf("Windows still lets this test end the process %d", cmd.Process.Pid)
	}
}

// hear takes what go-sing says for its installer to show.
func hear(t *testing.T) *bytes.Buffer {
	said := &bytes.Buffer{}
	usual := told
	told = said
	t.Cleanup(func() { told = usual })
	return said
}

// A go-sing that cannot be ended must keep the installer from going on, and must be told to the user. Its
// settings are still taken over once it is gone and the installer runs again, when no go-sing runs to be noted.
func TestGoSingThatCannotBeEndedCountsAsStillRunning(t *testing.T) {
	c := &cast{t: t, root: t.TempDir()}
	portable := c.place(`Downloads\go-sing.exe`)
	if err := os.Mkdir(filepath.Join(filepath.Dir(portable), config.GoSingDataDir), 0755); err != nil {
		t.Fatal(err)
	}
	closed := c.run(portable)
	c.closeToAll(closed)
	said := hear(t)

	found, left := stopGoSings(nil, c.within)
	if left != 1 {
		t.Errorf("%d processes count as still there, want the one that cannot be ended", left)
	}
	if !alive(closed) {
		t.Fatalf("the process that this test closed to everybody was ended")
	}
	if len(found) != 1 || !strings.EqualFold(longName(found[0].Program), longName(portable)) || found[0].User != layout.CurrentUser() {
		t.Errorf("noted %+v, want the go-sing that could not be ended, %s of the user %s", found, portable, layout.CurrentUser())
	}
	if want := fmt.Sprintf("(pid %d): %v", closed.Process.Pid, windows.ERROR_ACCESS_DENIED); !strings.HasPrefix(said.String(), "Could not stop ") || !strings.Contains(said.String(), want) {
		t.Errorf("the installer is told %q, want that the process could not be stopped, and why: %s", said.String(), want)
	}
}

// Windows reports success when it is asked for a privilege that the process does not hold, as that of a program
// without administrator rights.
func TestDebugPrivilegeIsReportedAsItIs(t *testing.T) {
	told := enableDebugPrivilege()
	t.Cleanup(func() { adjustDebugPrivilege(0) })
	name, err := windows.UTF16PtrFromString("SeDebugPrivilege")
	if err != nil {
		t.Fatal(err)
	}
	var privilege windows.LUID
	if err := windows.LookupPrivilegeValue(nil, name, &privilege); err != nil {
		t.Fatal(err)
	}
	// Room for the privileges of an administrator, of which Windows has fewer than forty.
	var held struct {
		count      uint32
		privileges [64]windows.LUIDAndAttributes
	}
	var size uint32
	if err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenPrivileges, (*byte)(unsafe.Pointer(&held)), uint32(unsafe.Sizeof(held)), &size); err != nil {
		t.Fatal(err)
	}
	enabled := false
	for _, one := range held.privileges[:held.count] {
		if one.Luid == privilege && one.Attributes&windows.SE_PRIVILEGE_ENABLED != 0 {
			enabled = true
		}
	}
	if enabled != (told == nil) {
		t.Errorf("the privilege is switched on: %v, and go-sing was told %v", enabled, told)
	}
	if elevation.IsElevated() != enabled {
		// Not a failure: an administrator may have been denied the privilege.
		t.Logf("the test has administrator rights: %v, and the privilege is switched on: %v", elevation.IsElevated(), enabled)
	}
}

func TestUninstallerStopsOnlyTheGoSingOfItsOwnFolder(t *testing.T) {
	usual := supervisorGrace
	supervisorGrace = 2 * time.Second
	t.Cleanup(func() { supervisorGrace = usual })
	c := &cast{t: t, root: t.TempDir()}
	portable := c.place(`Downloads\go-sing.exe`)
	portableSingBox := c.place(`Downloads\go-sing-data\sing-box.exe`)
	installed := c.place(`Program Files\go-sing\go-sing.exe`)
	installedSingBox := c.place(`Program Files\go-sing\sing-box.exe`)
	if err := os.WriteFile(filepath.Join(filepath.Dir(installed), layout.Marker), nil, 0644); err != nil {
		t.Fatal(err)
	}
	kept := []*exec.Cmd{c.run(portable), c.run(portableSingBox, "run")}
	ended := []*exec.Cmd{c.run(installed), c.run(installed, supervisor.Command, "ends-by-itself"), c.run(installedSingBox, "run")}

	own, err := os.Stat(filepath.Dir(installed))
	if err != nil {
		t.Fatal(err)
	}
	stopped, left := stopGoSings(nil, func(program string) bool {
		folder, err := os.Stat(filepath.Dir(program))
		return err == nil && os.SameFile(own, folder)
	})
	if left != 0 || len(stopped) != 0 {
		t.Errorf("%d processes are left, and %+v is noted; want neither", left, stopped)
	}
	for _, cmd := range ended {
		if alive(cmd) {
			t.Errorf("%s of the installed go-sing still runs", cmd.Path)
		}
	}
	for _, cmd := range kept {
		if !alive(cmd) {
			t.Errorf("%s, which is not what is uninstalled, was ended", cmd.Path)
		}
	}
}

func TestUserOfAProcessIsFoundInWindowsListAsWell(t *testing.T) {
	c := &cast{t: t, root: t.TempDir()}
	program := c.place(`Downloads\go-sing.exe`)
	if err := os.Mkdir(filepath.Join(filepath.Dir(program), config.GoSingDataDir), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := c.run(program)
	found := processes(config.GoSingExeName, isGoSing, c.within)
	defer closeAll(found)
	if len(found) != 1 || int(found[0].pid) != cmd.Process.Pid || found[0].supervisor || found[0].installed {
		t.Fatalf("found %+v, want the one go-sing of this test (pid %d)", found, cmd.Process.Pid)
	}
	// The list is what tells when Windows keeps the process's user from an administrator who asks the process.
	if listed := listedUsers()[found[0].pid]; listed != layout.CurrentUser() {
		t.Errorf("Windows' list names the user %q, want %q", listed, layout.CurrentUser())
	}
	if asked := layout.UserOfProcess(found[0].handle); asked != layout.CurrentUser() {
		t.Errorf("the process names the user %q, want %q", asked, layout.CurrentUser())
	}
}

func TestNoteForTheWindowKeepsWhatItHeld(t *testing.T) {
	if !elevation.IsElevated() {
		t.Skip("a folder for administrators can only be made with administrator rights")
	}
	dir, err := layout.EnsureAdminDirIn(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := []config.OlderGoSing{{Program: `C:\Users\one\Downloads\go-sing.exe`, User: "S-1-5-21-1-2-3-1001"}}
	second := []config.OlderGoSing{
		{Program: `D:\vpn\go-sing.exe`, User: "S-1-5-21-1-2-3-1002"},
		// Without a user there is nobody whose go-sing could take it over.
		{Program: `D:\other\go-sing.exe`, User: ""},
	}
	for _, stopped := range [][]config.OlderGoSing{first, nil, second} {
		if err := noteOlder(dir, stopped); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(dir.Older())
	if err != nil {
		t.Fatal(err)
	}
	note := config.ParseOlderNote(data)
	if len(note.Found) != 2 || note.Found[0].Program != first[0].Program || note.Found[1].Program != second[0].Program ||
		note.Found[1].User != second[0].User || note.Found[1].Number <= note.Found[0].Number {
		t.Errorf("the note holds %+v", note.Found)
	}
	descriptor, err := windows.GetNamedSecurityInfo(dir.Older(), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	// go-sing's window, which has no administrator rights, reads the note and must not be able to write one.
	if permissions := descriptor.String(); !strings.Contains(permissions, "(A;;FR;;;BU)") || strings.Count(permissions, "(A;") != 3 {
		t.Errorf("the note has the permissions %s, want users to read it and no more", permissions)
	}
}

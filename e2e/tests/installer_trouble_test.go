//go:build windows

package e2e

import (
	"encoding/json"
	"fmt"
	"go-sing/internal/appversion"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The tests in this file are about what keeps go-sing's installer or uninstaller from doing its work: a go-sing
// that does not end, a file that another program has open, a folder that is not go-sing's own. Either says why it
// gives up, changes nothing that it cannot finish, and does the work once what was in its way is gone.

var (
	procDebugActiveProcess        = kernel32.NewProc("DebugActiveProcess")
	procDebugActiveProcessStop    = kernel32.NewProc("DebugActiveProcessStop")
	procDebugSetProcessKillOnExit = kernel32.NewProc("DebugSetProcessKillOnExit")
)

// freeze makes a process one that Windows does not end, as a program that hangs in a driver is: the test becomes
// its debugger and answers nothing that Windows reports about it, and Windows waits for that answer before it lets
// the process go. The process takes no message meanwhile. What freeze returns lets it go on, or end if it was told to.
func (s *scenario) freeze(pid uint32) (thaw func()) {
	s.t.Helper()
	attached, asked, detached := make(chan error, 1), make(chan struct{}), make(chan error, 1)
	go func() {
		// Windows knows a debugger by the thread that attached it.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if ok, _, err := procDebugActiveProcess.Call(uintptr(pid)); ok == 0 {
			attached <- err
			return
		}
		// A test program that ends early must not take the process with it: the next test looks for what was left.
		procDebugSetProcessKillOnExit.Call(0)
		attached <- nil
		<-asked
		if ok, _, err := procDebugActiveProcessStop.Call(uintptr(pid)); ok == 0 {
			detached <- err
			return
		}
		detached <- nil
	}()
	if err := <-attached; err != nil {
		s.t.Fatalf("hold process %d as its debugger: %v", pid, err)
	}
	var once sync.Once
	thaw = func() {
		once.Do(func() {
			close(asked)
			if err := <-detached; err != nil {
				s.t.Errorf("let go of process %d: %v", pid, err)
			}
		})
	}
	// It runs before the scenario looks for the processes that the test left, which it could not end otherwise.
	s.t.Cleanup(thaw)
	return thaw
}

// hold opens a file as a program does that reads it and lets no other program change or remove it meanwhile, as
// a virus scanner does. What it returns closes the file.
func (s *scenario) hold(path string) (letGo func()) {
	s.t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		s.t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		s.t.Fatalf("open %s as a program that reads it: %v", path, err)
	}
	var once sync.Once
	letGo = func() { once.Do(func() { windows.CloseHandle(handle) }) }
	// Before the scenario removes what the test made.
	s.t.Cleanup(letGo)
	return letGo
}

// What go-sing does for its installer ends the programs of every user and makes a folder that all of them rely
// on, so a program without administrator rights must not get it done by asking go-sing.
func TestSetupCommandsNeedAdministratorRights(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	app := s.installed(fakeConfig("unbothered", nil))
	// The exit codes of "go-sing.exe setup ...", which internal/setup/setup.go names.
	const usage, notElevated = 2, 3
	for _, try := range []struct {
		arguments []string
		code      int
	}{
		{[]string{"setup", "prepare"}, notElevated},
		{[]string{"setup", "uninstall"}, notElevated},
		{[]string{"setup"}, usage},
		{[]string{"setup", "prepare", "now"}, usage},
	} {
		pid, err := user.Spawn(SpawnRequest{Exe: filepath.Join(s.dir, goSingExe), Args: try.arguments, Dir: s.dir})
		if err != nil {
			t.Fatal(err)
		}
		result, err := user.Wait(pid, scaled(30*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if !result.Exited {
			user.Kill(pid)
			t.Fatalf("go-sing.exe %s did not end", strings.Join(try.arguments, " "))
		}
		if result.Code != try.code {
			t.Errorf("go-sing.exe %s ended with code %d, want %d", strings.Join(try.arguments, " "), result.Code, try.code)
		}
	}
	if !app.running() {
		t.Errorf("a program without administrator rights had go-sing stopped: %s", app.exitReason())
	}
	if _, err := os.Lstat(i.shared); err == nil {
		t.Errorf("a program without administrator rights had %s made", i.shared)
	}
	if found, want := strings.Join(entries(t, s.dir), " "), dataDirName+`\ `+goSingExe+" libgallium_wgl.dll opengl32.dll"; found != want {
		t.Errorf("%s holds %q, want %s", s.dir, found, want)
	}
}

// A go-sing that does not end would run on beside the new one, with files of its own that the installer cannot
// take over. The installer says so and installs nothing. Once that go-sing is gone, the installer does its work,
// and the go-sing that it could not stop is taken over like one that it stopped. Its folder is of the kind that
// Windows itself makes, so that the installer has to name it in letters that are not Latin ones.
func TestInstallerRefusesWhileAGoSingCannotBeStopped(t *testing.T) {
	s := newScenarioIn(t, false, oddDir)
	i := newInstallation(s)
	config := fakeConfig("frozen", nil)
	older := s.installed(config)
	subscription := s.content.URL + "/sub/main"
	oldDir := s.dir
	thaw := s.freeze(older.PID)

	log := i.refused(setupRefused)
	i.assertSaid(log, "go-sing is still running and could not be stopped", "Quit go-sing from its icon in the notification area",
		fmt.Sprintf("Could not stop %s (pid %d)", filepath.Join(oldDir, goSingExe), older.PID))
	i.assertNothingInstalled()
	if saved := s.savedAppConfig(); saved.SubscriptionURL != subscription {
		t.Errorf("the settings of the go-sing in %s are %+v after the installer gave up, want its subscription %s", oldDir, saved, subscription)
	}

	// The installer told Windows to end the process, which Windows does as soon as it can.
	thaw()
	older.waitExit(15 * time.Second)
	i.install(setupFolder)
	i.assertNoted(oldDir)
	i.enter()
	app := s.launch()
	app.waitForStart("Start", true)
	i.assertTookOver(app, oldDir, subscription)
	if s.readData("config.json") != config {
		t.Errorf("config.json in %s holds %.80q, want the config of the go-sing that the installer could not stop at first", i.settings, s.readData("config.json"))
	}
}

// An uninstaller that went on while go-sing runs would leave the program that runs, and the folder with it, and
// take away what tells Windows how to remove them. It removes nothing, and does its work once go-sing is gone.
func TestUninstallerRefusesWhileGoSingCannotBeStopped(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	subscription := s.serveSubscription("default", fakeConfig("stays", nil))
	i.install(setupFolder)
	i.enter()
	app := s.launch()
	app.waitForStart("Start", true)
	programs, shared := strings.Join(entries(t, i.programs), " "), strings.Join(entries(t, i.shared), " ")
	thaw := s.freeze(app.PID)

	bar.say("run go-sing's uninstaller, which should give up")
	if code := i.run(i.uninstaller(), "uninstall"); code != uninstallRefused {
		t.Fatalf("go-sing's uninstaller ended with code %d while go-sing could not be stopped, want %d", code, uninstallRefused)
	}
	i.assertSaid(i.said(), "go-sing is still running and could not be stopped", "uninstall it again",
		fmt.Sprintf("Could not stop %s (pid %d)", filepath.Join(i.programs, goSingExe), app.PID))
	i.assertInstalled(appversion.Number)
	if found := strings.Join(entries(t, i.programs), " "); found != programs {
		t.Errorf("%s holds %q after the uninstaller gave up, and held %q before", i.programs, found, programs)
	}
	if found := strings.Join(entries(t, i.shared), " "); found != shared {
		t.Errorf("%s holds %q after the uninstaller gave up, and held %q before", i.shared, found, shared)
	}
	if _, err := os.Stat(i.desktop); err != nil {
		t.Errorf("the uninstaller gave up and still removed the shortcut %s", i.desktop)
	}
	if saved := s.savedAppConfig(); saved.SubscriptionURL != subscription {
		t.Errorf("the settings in %s are %+v after the uninstaller gave up, want the subscription %s", i.settings, saved, subscription)
	}

	thaw()
	app.waitExit(15 * time.Second)
	i.uninstall()
	s.eventually("the uninstaller should remove what the installer put into Program Files", 15*time.Second, func() (bool, string) {
		found := strings.Join(entries(t, i.programs), " ")
		return found == "libgallium_wgl.dll opengl32.dll", "the folder holds " + found
	})
	for _, path := range []string{i.shared, i.startMenu, i.desktop, filepath.Join(i.settings, "app_config.json")} {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("%s is still there after go-sing was uninstalled", path)
		}
	}
	if i.listed() {
		t.Errorf("Windows still lists go-sing among the installed apps")
	}
}

// Another program may have a file of the installed go-sing open, as a virus scanner does, and Setup cannot replace
// a file that is open. It must not pass that for an upgrade. What it leaves still works, and Setup finishes the
// upgrade when it is run again.
func TestUpgradeThatCannotReplaceAFileIsFinishedLater(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	subscription := s.serveSubscription("default", fakeConfig("in-use", nil))
	i.install(setupOlderFolder)
	i.enter()
	app := s.launch()
	app.waitForStart("Start", true)
	app.quit(false)
	app.waitExit(30 * time.Second)
	singBox := filepath.Join(i.programs, singBoxExe)
	letGo := s.hold(singBox)

	log := i.refused(setupAborted)
	i.assertSaid(log, singBox, "An error occurred while trying to replace the existing file")
	// Setup is as far as the file that it could not replace: what Windows lists is still the version of that file.
	i.assertInstalled(olderVersion)
	if installed, _ := os.ReadFile(singBox); string(installed) != string(fakeVariant(olderSingBox)) {
		t.Errorf("the sing-box.exe in %s is no longer the one that another program has open", i.programs)
	}
	app = s.launch()
	if state := app.waitForStart("Start", true); state.URL != subscription {
		t.Errorf("after the upgrade that failed the URL field shows %q, want the subscription %s", state.URL, subscription)
	}
	app.mustPress("start")
	s.waitLaunches(1)
	app.waitRunning()

	// The other program is done with the file, and the user runs the installer again, with the VPN up.
	letGo()
	i.install(setupFolder)
	s.assertNoGoSingLeft()
	i.assertInstalled(appversion.Number)
	if installed, _ := os.ReadFile(singBox); string(installed) != string(fakebox) {
		t.Errorf("the sing-box.exe in %s is not the one that the new installer brings", i.programs)
	}
	again := s.launch()
	again.waitForStart("Start", true)
	again.mustPress("start")
	s.waitLaunches(2)
	again.waitRunning()
	again.mustPress("stop")
	s.waitNoSingBox("Stop should end sing-box")
	again.waitStopped()
}

// Any user can make a folder in ProgramData. One who makes go-sing's folder there before go-sing is installed
// could leave a note in it that names a subscription of their choosing, for the go-sing of whoever installs it, and
// sing-box runs what a subscription says with administrator rights. The installer moves such a folder aside and
// makes its own, and installs nothing where it cannot.
func TestInstallerDoesNotUseAFolderThatAUserMade(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	byDefault := s.serveSubscription("default", fakeConfig("by-default", nil))
	planted := s.serveSubscription("planted", fakeConfig("planted", nil))

	// What passes for a go-sing that the installer stopped: a program of that name, and settings beside it.
	decoy := filepath.Join(s.home, "decoy")
	settings, _ := json.Marshal(appConfig{SubscriptionURL: planted})
	for path, content := range map[string][]byte{
		filepath.Join(decoy, goSingExe):                      []byte("not a program"),
		filepath.Join(decoy, dataDirName, "app_config.json"): settings,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	note, _ := json.Marshal(map[string]any{"found": []map[string]any{
		{"number": time.Now().UnixMilli(), "program": filepath.Join(decoy, goSingExe), "user": i.user},
	}})
	if err := os.Mkdir(i.shared, 0755); err != nil {
		t.Fatalf("make %s without administrator rights, as any user can: %v", i.shared, err)
	}
	notePath := filepath.Join(i.shared, "older.json")
	if err := os.WriteFile(notePath, note, 0644); err != nil {
		t.Fatal(err)
	}

	// Windows does not move a folder while a program has a file of it open.
	letGo := s.hold(notePath)
	log := i.refused(setupRefused)
	i.assertSaid(log, "Setup could not make the folder "+i.shared+" its own", "close the program that has a file of it open", "could not be moved aside")
	i.assertNothingInstalled()
	if kept, _ := os.ReadFile(notePath); string(kept) != string(note) {
		t.Errorf("the installer gave up and still changed the folder that it could not move: %s holds %q", notePath, kept)
	}

	letGo()
	i.install(setupFolder)
	aside, _ := filepath.Glob(i.shared + ".untrusted-*")
	if len(aside) != 1 {
		t.Fatalf("the installer should have moved the user's folder aside: found %v", aside)
	}
	if moved, _ := os.ReadFile(filepath.Join(aside[0], "older.json")); string(moved) != string(note) {
		t.Errorf("%s does not hold what the user's folder held: older.json is %q", aside[0], moved)
	}
	if _, err := os.Lstat(notePath); err == nil {
		t.Errorf("go-sing's own folder holds a note although the installer stopped no go-sing: %s", i.asAdmin(notePath))
	}
	assertRefused(t, "write a note into "+i.shared, os.WriteFile(notePath, note, 0644))

	i.enter()
	app := s.launch()
	state := app.waitForState("go-sing should take the default subscription", 60*time.Second, func(state State) (bool, string) {
		return state.Button("start").Enabled && state.URL == byDefault && i.savedAppConfig().SubscriptionURL == byDefault,
			fmt.Sprintf("the URL field shows %q and the settings hold %+v, want %s", state.URL, i.savedAppConfig(), byDefault)
	})
	if strings.Contains(state.Logs, "Took over") || s.content.Hits("/sub/planted") != 0 {
		t.Errorf("go-sing went by a note that a user left: it fetched the subscription in it %d times, and its log says:\n%s",
			s.content.Hits("/sub/planted"), indent(lastLines(state.Logs, 10)))
	}
	if found := strings.Join(entries(t, decoy), " "); found != dataDirName+`\ `+goSingExe {
		t.Errorf("%s holds %q, want what the test put there", decoy, found)
	}
}

// A file of the go-sing that the installer stopped may be open in another program when the installed go-sing
// starts. The subscription is taken over all the same, and what could not be removed is removed at a later start.
func TestOlderGoSingThatCannotBeRemovedIsRemovedLater(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	config := fakeConfig("held", nil)
	s.installed(config)
	subscription := s.content.URL + "/sub/main"
	oldDir, oldData := s.dir, s.dataDir
	i.install(setupFolder)
	s.assertNoGoSingLeft()
	i.assertNoted(oldDir)
	letGo := s.hold(filepath.Join(oldData, "config.json"))

	i.enter()
	app := s.launch()
	state := app.waitForState("go-sing should take over the subscription of the go-sing that the installer stopped", 60*time.Second,
		func(state State) (bool, string) {
			return state.Button("start").Enabled && state.URL == subscription && i.savedAppConfig().SubscriptionURL == subscription,
				fmt.Sprintf("the URL field shows %q and the settings hold %+v, want %s", state.URL, i.savedAppConfig(), subscription)
		})
	for _, line := range []string{"Took over the subscription of the go-sing in " + oldDir, "Warning: Could not remove " + oldData} {
		if !strings.Contains(state.Logs, line) {
			t.Errorf("go-sing's log does not say %q:\n%s", line, indent(lastLines(state.Logs, 12)))
		}
	}
	if s.readData("config.json") != config {
		t.Errorf("config.json in %s holds %.80q, want the config of the go-sing that the installer stopped", i.settings, s.readData("config.json"))
	}
	// The program goes first, so that nobody starts a go-sing whose settings are half gone.
	if _, err := os.Lstat(filepath.Join(oldDir, goSingExe)); err == nil {
		t.Errorf("%s is still there", filepath.Join(oldDir, goSingExe))
	}
	if _, err := os.Lstat(filepath.Join(oldData, "config.json")); err != nil {
		t.Errorf("the file that another program has open is gone: %v", err)
	}
	app.quit(false)
	app.waitExit(30 * time.Second)

	letGo()
	again := s.launch()
	again.waitForStart("Start", true)
	state = again.waitForLog("Removed the go-sing that the installer stopped, "+filepath.Join(oldDir, goSingExe), 30*time.Second)
	if strings.Contains(state.Logs, "Warning") || strings.Contains(state.Logs, "Took over") {
		t.Errorf("at its second start go-sing should only say that it removed the older go-sing:\n%s", indent(lastLines(state.Logs, 10)))
	}
	if found, want := strings.Join(entries(t, oldDir), " "), "libgallium_wgl.dll opengl32.dll"; found != want {
		t.Errorf("%s holds %q after the second start, want %s", oldDir, found, want)
	}
	if state.URL != subscription {
		t.Errorf("at its second start go-sing shows the subscription %q, want %s", state.URL, subscription)
	}
	again.quit(false)
	again.waitExit(30 * time.Second)

	// The older go-sing is dealt with: the third start says nothing about it.
	third := s.launch()
	if state := third.waitForStart("Start", true); state.URL != subscription || strings.Contains(state.Logs, "the installer stopped") {
		t.Errorf("at its third start go-sing shows the subscription %q, want %q, and its log should not speak of the older go-sing:\n%s",
			state.URL, subscription, indent(lastLines(state.Logs, 8)))
	}
}

// A virus scanner may have taken go-sing.exe away. The uninstaller still removes what the installer put in place,
// and says what stays: only go-sing.exe can tell that its folder in ProgramData is its own to remove.
func TestUninstallerDoesWithoutGoSingExe(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	s.serveSubscription("default", fakeConfig("orphaned", nil))
	i.install(setupFolder)
	i.enter()
	app := s.launch()
	app.waitForStart("Start", true)
	app.quit(false)
	app.waitExit(30 * time.Second)
	program := filepath.Join(i.programs, goSingExe)
	// Windows keeps the file of a program that has just ended locked for a moment.
	s.eventually("an administrator should be able to remove go-sing.exe", 15*time.Second, func() (bool, string) {
		output, _ := admin.Run("cmd.exe", "/C", "del", "/F", "/Q", program)
		_, err := os.Lstat(program)
		return err != nil, output
	})

	i.uninstall()
	i.waitSaid("go-sing.exe could not be started", "go-sing.exe was missing, so what go-sing made while it ran could not be removed", i.shared, i.settings)
	s.eventually("the uninstaller should remove what the installer put into Program Files", 15*time.Second, func() (bool, string) {
		found := strings.Join(entries(t, i.programs), " ")
		return found == "libgallium_wgl.dll opengl32.dll", "the folder holds " + found
	})
	for _, shortcut := range []string{i.startMenu, i.desktop} {
		if _, err := os.Lstat(shortcut); err == nil {
			t.Errorf("the shortcut %s is still there", shortcut)
		}
	}
	if i.listed() {
		t.Errorf("Windows still lists go-sing among the installed apps")
	}
	// What the uninstaller said that stays.
	for _, path := range []string{filepath.Join(i.shared, "setup.log"), filepath.Join(i.settings, "app_config.json")} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("the uninstaller removed what only go-sing.exe may remove: %v", err)
		}
	}
}

//go:build windows

package e2e

import (
	"encoding/json"
	"fmt"
	"go-sing/internal/appversion"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests in this file go through go-sing's installer and uninstaller as people do: in their windows, as one of
// several users of a PC, and as a user without administrator rights for whom an administrator types in their
// password. The other tests of the installer run it without its windows, as the one user of the machine.

// processOf finds a process by its number.
func processOf(t *testing.T, pid uint32) (Process, bool) {
	t.Helper()
	processes, err := admin.Processes()
	if err != nil {
		t.Fatal(err)
	}
	for _, process := range processes {
		if process.PID == pid {
			return process, true
		}
	}
	return Process{}, false
}

// goSingOf starts a go-sing of that user from the scenario's folder, as every go-sing before the installer was
// kept, with a subscription of their own. It returns that go-sing and the subscription.
func (s *scenario) goSingOf(other *windowsUser, config string) (*App, string) {
	s.t.Helper()
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	subscription := s.serveSubscription("main", config)
	s.install(fakebox, installedVersion, subscription, config)
	app := s.launchWith(other.sys)
	s.app = app
	app.waitForStart("Start", true)
	if process, ok := processOf(s.t, app.PID); !ok || process.User != other.sid {
		s.t.Fatalf("the go-sing that %s started runs as %q, want %s", other.name, process.User, other.sid)
	}
	return app, subscription
}

// settingsOf reads what the installed go-sing keeps for that user in their profile: their settings, and the config
// of their subscription.
func settingsOf(other *windowsUser) (saved appConfig, config string) {
	folder := filepath.Join(other.localAppData, "go-sing")
	if text, err := other.read(filepath.Join(folder, "app_config.json")); err == nil {
		json.Unmarshal([]byte(text), &saved)
	}
	config, _ = other.read(filepath.Join(folder, "config.json"))
	return saved, config
}

// TestInstallerWizardInstallsAndStartsGoSing goes through the installer's wizard as a user who takes what it offers,
// lets its last page start go-sing, and removes go-sing as Windows' list of installed apps does.
func TestInstallerWizardInstallsAndStartsGoSing(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	delivery := s.release(installedVersion, fakebox)
	s.content.ServeJSON("/delivery", delivery)
	s.serveSubscription("default", fakeConfig("wizard", nil))
	i.placeLibraries()

	port := freePort(t)
	pid := i.startWizard(user, port)
	wizard := i.waitTopWindow("the installer should show its wizard", wizardTitle, "", "", 60*time.Second)
	said, last := i.clickThroughWizard(wizard)
	if last != finishedPage {
		t.Fatalf("the wizard stopped at the page %q, which says:\n%s", last, indent(said[last]))
	}
	for page, text := range map[string]string{
		"Information":             "GNU General Public License",
		"Select Additional Tasks": "Select the additional tasks you would like Setup to perform while installing go-sing",
		"Ready to Install":        "Create a desktop shortcut",
		finishedPage:              "Setup has finished installing go-sing on your computer.",
	} {
		if !strings.Contains(said[page], text) {
			t.Errorf("the wizard's page %q does not say %q; it says:\n%s", page, text, indent(said[page]))
		}
	}
	i.press(wizard, "&Finish")
	app, process := i.startedGoSing(user, port)
	if process.Elevated || process.User != i.user {
		t.Errorf("the wizard started go-sing as %s, with administrator rights: %v; want it started as the user who ran the installer, %s, without them",
			process.User, process.Elevated, i.user)
	}
	if code := i.exitOf(user, pid, "the installer", 60*time.Second); code != 0 {
		t.Errorf("the installer ended with code %d", code)
	}
	i.assertInstalled(appversion.Number)
	if _, err := os.Stat(i.desktop); err != nil {
		t.Errorf("the wizard made no shortcut on the desktop, which it offers by default: %v", err)
	}

	i.enter()
	window := app.waitWindow(true, 30*time.Second)
	if want := windowTitle + " (v" + appversion.Number + ")"; window.Title != want {
		t.Errorf("the window's title is %q, want %q", window.Title, want)
	}
	if state := app.waitForStart("Start", true); state.URL != delivery.DefaultSubscriptionURL {
		t.Errorf("the URL field shows %q, want the default subscription %q", state.URL, delivery.DefaultSubscriptionURL)
	}
	app.mustPress("start")
	if running := s.waitSingBoxRunning(); !running.Elevated {
		t.Errorf("sing-box runs without administrator rights")
	}
	app.waitRunning()

	i.uninstallByHand(user, nil)
	if app.running() {
		t.Errorf("go-sing still runs after it was uninstalled")
	}
	s.waitNoSingBox("the uninstaller should stop sing-box")
	s.eventually("the uninstaller should remove what the installer put into Program Files", 15*time.Second, func() (bool, string) {
		found := strings.Join(entries(t, i.programs), " ")
		return found == `fakebox\ libgallium_wgl.dll opengl32.dll`, "the folder holds " + found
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

// What keeps the installer or the uninstaller from its work is said in its window, where its user sees it, with the
// go-sing that would not stop.
func TestInstallerWindowsSayWhyTheyCannotGoOn(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	older := s.installed(fakeConfig("frozen", nil))
	oldDir := s.dir
	thaw := s.freeze(older.PID)

	pid := i.startWizard(user, freePort(t))
	wizard := i.waitTopWindow("the installer should show its wizard", wizardTitle, "", "", 60*time.Second)
	said, last := i.clickThroughWizard(wizard)
	if last != preparingPage {
		t.Fatalf("the wizard went on to the page %q although a go-sing could not be stopped; it says:\n%s", last, indent(said[last]))
	}
	for _, line := range []string{"go-sing is still running and could not be stopped", "Quit go-sing from its icon in the notification area",
		fmt.Sprintf("Could not stop %s (pid %d)", filepath.Join(oldDir, goSingExe), older.PID)} {
		if !strings.Contains(said[preparingPage], line) {
			t.Errorf("the wizard does not say %q; it says:\n%s", line, indent(said[preparingPage]))
		}
	}
	i.press(wizard, "Cancel")
	if code := i.exitOf(user, pid, "the installer", 60*time.Second); code != setupRefused {
		t.Errorf("the installer ended with code %d once it was cancelled, want %d", code, setupRefused)
	}
	i.assertNothingInstalled()
	thaw()
	older.waitExit(15 * time.Second)

	i.install(setupFolder)
	i.enter()
	app := s.launch()
	app.waitForStart("Start", true)
	thaw = s.freeze(app.PID)
	pid = i.startUninstaller(user, nil)
	box := i.waitTopWindow("the uninstaller should say why it cannot go on", "", messageBoxClass,
		"go-sing is still running and could not be stopped", 2*time.Minute)
	text := shownIn(i.controls(box))
	for _, line := range []string{"uninstall it again", fmt.Sprintf("Could not stop %s (pid %d)", filepath.Join(i.programs, goSingExe), app.PID)} {
		if !strings.Contains(text, line) {
			t.Errorf("the uninstaller does not say %q; it says:\n%s", line, indent(text))
		}
	}
	i.press(box, "OK")
	if code := i.exitOf(user, pid, "the uninstaller", 60*time.Second); code != uninstallRefused {
		t.Errorf("the uninstaller ended with code %d, want %d", code, uninstallRefused)
	}
	i.assertInstalled(appversion.Number)
	thaw()
	app.waitExit(15 * time.Second)
}

// A PC may have more users than the one who installs go-sing, with a go-sing of their own in a folder of theirs, as
// every go-sing before the installer was kept. The installer stops that go-sing as well. Its user finds their
// subscription in the installed go-sing when they first start it, and nobody else gets it.
func TestInstallerStopsTheGoSingOfAnotherUser(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	other := s.newUser(otherUserName)
	config := fakeConfig("theirs", nil)
	theirs, subscription := s.goSingOf(other, config)
	byDefault := s.serveSubscription("default", fakeConfig("by-default", nil))
	oldDir := s.dir

	i.install(setupFolder)
	if theirs.running() {
		t.Errorf("the go-sing of %s still runs after the installer", other.name)
	}
	s.assertNoGoSingLeft()
	i.assertNotedOf(oldDir, other.sid)

	i.enter()
	mine := s.launch()
	state := mine.waitForState("the installed go-sing should take the default subscription for the user who installed it", 60*time.Second,
		func(state State) (bool, string) {
			return state.Button("start").Enabled && state.URL == byDefault && i.savedAppConfig().SubscriptionURL == byDefault,
				fmt.Sprintf("the URL field shows %q and the settings hold %+v, want %s", state.URL, i.savedAppConfig(), byDefault)
		})
	if strings.Contains(state.Logs, oldDir) {
		t.Errorf("the go-sing of the user who installed it speaks of the go-sing of %s:\n%s", other.name, indent(lastLines(state.Logs, 10)))
	}
	mine.quit(false)
	mine.waitExit(30 * time.Second)
	if _, err := os.Stat(filepath.Join(oldDir, goSingExe)); err != nil {
		t.Fatalf("the go-sing of the user who installed it removed the go-sing of %s: %v", other.name, err)
	}

	// Windows lets one go-sing run in a session at a time, and both users' are in this one.
	again := s.launchWith(other.sys)
	s.app = again
	state = again.waitForState(fmt.Sprintf("the installed go-sing of %s should take over their subscription", other.name), 30*time.Second,
		func(state State) (bool, string) {
			saved, _ := settingsOf(other)
			return state.URL == subscription && saved.SubscriptionURL == subscription,
				fmt.Sprintf("the URL field shows %q and their settings hold %+v, want %s", state.URL, saved, subscription)
		})
	for _, line := range []string{"Took over the subscription of the go-sing in " + oldDir, "Removed the go-sing that the installer stopped, " + filepath.Join(oldDir, goSingExe)} {
		if !strings.Contains(state.Logs, line) {
			t.Errorf("go-sing's log does not say %q:\n%s", line, indent(lastLines(state.Logs, 12)))
		}
	}
	if _, got := settingsOf(other); got != strings.TrimSpace(config) {
		t.Errorf("the config of %s in their profile is %.80q, want the one of their go-sing", other.name, got)
	}
	if found, want := entries(t, oldDir), "libgallium_wgl.dll opengl32.dll"; strings.Join(found, " ") != want {
		t.Errorf("%s holds %v after the installed go-sing took over, want %s", oldDir, found, want)
	}
	again.quit(false)
	again.waitExit(30 * time.Second)
	if saved := s.savedAppConfig(); saved.SubscriptionURL != byDefault {
		t.Errorf("the settings of the user who installed go-sing are %+v after %s took over theirs, want %s", saved, other.name, byDefault)
	}
}

// Most users of a family's PC have no administrator rights. Such a user runs the installer, and Windows asks for an
// administrator's password, which an administrator types in for them; their VPN asks for it as well. Setup then
// runs as the administrator, and must still stop the user's own go-sing, start the installed one as the user, and
// leave the user's subscription to them. The uninstaller removes the settings of the administrator whose password
// it got, and leaves the user's, as the README says.
func TestStandardUserInstallsWithAnAdministratorsPassword(t *testing.T) {
	s := newScenario(t, false)
	s.withCredentialPrompt()
	i := newInstallation(s)
	other := s.newUser(otherUserName)
	config := fakeConfig("of-a-standard-user", nil)
	older, subscription := s.goSingOf(other, config)
	oldDir := s.dir
	i.placeLibraries()

	port := freePort(t)
	pid := i.startWizard(other.sys, port)
	s.typePassword()
	wizard := i.waitTopWindow("the installer should show its wizard", wizardTitle, "", "", 60*time.Second)
	said, last := i.clickThroughWizard(wizard)
	if last != finishedPage {
		t.Fatalf("the wizard stopped at the page %q, which says:\n%s", last, indent(said[last]))
	}
	if older.running() {
		t.Errorf("the go-sing of %s still runs after the installer", other.name)
	}
	i.assertNotedOf(oldDir, other.sid)
	i.press(wizard, "&Finish")
	app, process := i.startedGoSing(other.sys, port)
	if process.Elevated || process.User != other.sid {
		t.Errorf("the wizard started go-sing as %s, with administrator rights: %v; want it started as %s (%s), who ran the installer, without them",
			process.User, process.Elevated, other.name, other.sid)
	}
	if code := i.exitOf(other.sys, pid, "the installer", 60*time.Second); code != 0 {
		t.Errorf("the installer ended with code %d", code)
	}
	state := app.waitForState(fmt.Sprintf("the installed go-sing should take over the subscription of %s", other.name), 30*time.Second,
		func(state State) (bool, string) {
			saved, _ := settingsOf(other)
			return state.Button("start").Enabled && state.URL == subscription && saved.SubscriptionURL == subscription,
				fmt.Sprintf("the URL field shows %q and their settings hold %+v, want %s", state.URL, saved, subscription)
		})
	if line := "Took over the subscription of the go-sing in " + oldDir; !strings.Contains(state.Logs, line) {
		t.Errorf("go-sing's log does not say %q:\n%s", line, indent(lastLines(state.Logs, 12)))
	}
	// The administrator did not start go-sing, which keeps no settings for them.
	if _, err := os.Lstat(i.settings); err == nil {
		t.Errorf("the installer made %s for the administrator whose password it got: %v", i.settings, entries(t, i.settings))
	}

	i.enter()
	app.mustPress("start")
	s.typePassword()
	record := s.waitLaunches(1)[0]
	if running := s.waitSingBoxRunning(); !running.Elevated {
		t.Errorf("sing-box runs without administrator rights")
	}
	app.waitRunning()
	app.waitForLog("VPN connection established", 15*time.Second)
	// sing-box runs as the administrator, and in the folder of the user whose VPN it is.
	run := filepath.Join(i.shared, "run", other.sid)
	if !samePath(record.ConfigPath, filepath.Join(run, "config.json")) || !samePath(record.WorkingDir, run) {
		t.Errorf("sing-box runs in %q with the config %q, want the folder %s and its config.json", record.WorkingDir, record.ConfigPath, run)
	}
	s.eventually(other.name+" should be able to read the log of their VPN", 15*time.Second, func() (bool, string) {
		log, err := other.read(s.singBoxLog())
		return err == nil && strings.Contains(log, "sing-box started"), fmt.Sprintf("%s holds %.200q (%v)", s.singBoxLog(), log, err)
	})
	_, err := os.ReadFile(s.singBoxLog())
	assertRefused(t, "read the log of another user's VPN", err)
	app.mustPress("stop")
	s.waitNoSingBox("Stop should end sing-box")
	app.waitStopped()

	// What the administrator has of go-sing goes when they give the uninstaller their password.
	adminSettings := filepath.Join(i.settings, "app_config.json")
	if err := os.MkdirAll(i.settings, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adminSettings, []byte(`{"subscription_url": "https://example.invalid/of-the-administrator"}`), 0644); err != nil {
		t.Fatal(err)
	}
	i.uninstallByHand(other.sys, s.typePassword)
	if app.running() {
		t.Errorf("the go-sing of %s still runs after go-sing was uninstalled", other.name)
	}
	if _, err := os.Lstat(adminSettings); err == nil {
		t.Errorf("the uninstaller left %s, the settings of the administrator whose password it got", adminSettings)
	}
	if saved, _ := settingsOf(other); saved.SubscriptionURL != subscription {
		t.Errorf("the settings of %s hold %+v after go-sing was uninstalled, want their subscription %s: they remove them from their profile themselves",
			other.name, saved, subscription)
	}
	if i.listed() {
		t.Errorf("Windows still lists go-sing among the installed apps")
	}
}

//go:build windows

package e2e

import (
	"encoding/json"
	"fmt"
	"go-sing/internal/appversion"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The tests in this file run go-sing's installer, which run.sh builds in this machine, and the go-sing that it puts
// into Program Files. The tests have no administrator rights, as go-sing's window has none; the installer and the
// uninstaller get them from the agent, as a user's get them from Windows' prompt.

const (
	// setupFolder holds the installer whose sing-box.exe is the stand-in, setupRealFolder the one that is built as
	// a release is and brings the real sing-box.
	setupFolder     = "setup"
	setupRealFolder = "setup-real"
	// setupOlderFolder holds an installer that passes for an earlier release: it says that it installs olderVersion,
	// and its sing-box.exe is fakeVariant(olderSingBox).
	setupOlderFolder = "setup-older"
	olderVersion     = "0.9.0"
	olderSingBox     = "older"
	// release12Exe is go-sing 1.2 as released, which run.sh puts next to the test program: the last go-sing that
	// came without an installer.
	release12Exe = "go-sing-1.2.exe"
	// uninstallKey is where Windows keeps what its list of installed apps says about go-sing.
	uninstallKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\{7F5C555D-2132-417E-ACF0-FCD24FAD1E64}_is1`
	// setupRefused is the installer's exit code when it finds, before it copies a file, that it cannot go on, and
	// setupAborted the one when it gives up while it copies them.
	setupRefused = 7
	setupAborted = 5
	// uninstallRefused is the uninstaller's exit code when it removes nothing.
	uninstallRefused = 1
)

// installation is go-sing as its installer puts it on the machine, which has one such go-sing for all tests.
type installation struct {
	*scenario
	// programs is go-sing's folder in Program Files, shared the one in ProgramData, and settings the one among the
	// user's application data.
	programs, shared, settings string
	startMenu, desktop         string
	// user is the tests' user as Windows names users.
	user string
	// current is true once the scenario's go-sing is the installed one.
	current bool
	runs    int
	lastLog string
}

func newInstallation(s *scenario) *installation {
	s.t.Helper()
	folder := func(id *windows.KNOWNFOLDERID) string {
		path, err := windows.KnownFolderPath(id, windows.KF_FLAG_DEFAULT)
		if err != nil {
			s.t.Fatal(err)
		}
		return path
	}
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		s.t.Fatal(err)
	}
	i := &installation{
		scenario:  s,
		programs:  filepath.Join(folder(windows.FOLDERID_ProgramFiles), "go-sing"),
		shared:    filepath.Join(folder(windows.FOLDERID_ProgramData), "go-sing"),
		settings:  filepath.Join(folder(windows.FOLDERID_LocalAppData), "go-sing"),
		startMenu: filepath.Join(folder(windows.FOLDERID_CommonPrograms), "go-sing.lnk"),
		desktop:   filepath.Join(folder(windows.FOLDERID_PublicDesktop), "go-sing.lnk"),
		user:      tokenUser.User.Sid.String(),
	}
	// A test that was cut short may have left go-sing installed.
	if left := i.sweep(); left != "" {
		s.t.Fatalf("an earlier test left what cannot be removed: %s", left)
	}
	// The scenario sweeps once more when the test ends, after it has looked at what a failure left.
	s.setup = i
	return i
}

func (i *installation) uninstaller() string {
	return filepath.Join(i.programs, "unins000.exe")
}

// endInstallers ends what a test left of the installer and the uninstaller, as a wizard that waits for a press.
func endInstallers() {
	processes, err := admin.Processes()
	if err != nil {
		return
	}
	for _, process := range processes {
		name := strings.ToLower(process.Name)
		// Setup unpacks itself as go-sing-<version>-setup.tmp, and the uninstaller copies itself as _iu<letters>.tmp.
		if name == "unins000.exe" || (strings.HasPrefix(name, "_iu") && strings.HasSuffix(name, ".tmp")) ||
			(strings.HasPrefix(name, "go-sing-") && (strings.HasSuffix(name, "-setup.exe") || strings.HasSuffix(name, "-setup.tmp"))) {
			admin.Kill(process.PID)
		}
	}
}

// sweep takes go-sing off the machine, whatever a test made of it, and says what is still there.
func (i *installation) sweep() (left string) {
	endInstallers()
	if _, err := os.Stat(i.uninstaller()); err == nil {
		i.run(i.uninstaller(), "sweep")
	}
	admin.Run("cmd.exe", "/C", "rmdir", "/S", "/Q", i.programs)
	admin.Run("cmd.exe", "/C", "rmdir", "/S", "/Q", i.shared)
	// A folder in ProgramData that was not go-sing's own is moved aside.
	aside, _ := filepath.Glob(i.shared + ".untrusted-*")
	for _, folder := range aside {
		admin.Run("cmd.exe", "/C", "rmdir", "/S", "/Q", folder)
	}
	admin.Run("cmd.exe", "/C", "del", "/F", "/Q", i.startMenu, i.desktop)
	admin.Run("reg.exe", "delete", `HKLM\`+uninstallKey, "/f")
	os.RemoveAll(i.settings)

	var remaining []string
	for _, path := range append([]string{i.programs, i.shared, i.settings, i.startMenu, i.desktop}, aside...) {
		if _, err := os.Lstat(path); err == nil {
			remaining = append(remaining, path)
		}
	}
	if i.listed() {
		remaining = append(remaining, "go-sing's entry among the installed apps")
	}
	return strings.Join(remaining, ", ")
}

// listed says whether Windows shows go-sing among the installed apps.
func (i *installation) listed() bool {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	key.Close()
	return true
}

// version is the version of go-sing in Windows' list of installed apps, and empty if go-sing is not in the list.
func (i *installation) version() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	version, _, _ := key.GetStringValue("DisplayVersion")
	return version
}

// run starts the installer or the uninstaller with administrator rights and without its windows, and returns its
// exit code.
func (i *installation) run(program, name string, more ...string) int {
	i.t.Helper()
	i.runs++
	i.lastLog = filepath.Join(i.home, fmt.Sprintf("%s-%d.log", name, i.runs))
	pid, err := admin.Spawn(SpawnRequest{
		Exe:  program,
		Args: append([]string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/LOG=" + i.lastLog}, more...),
		Dir:  i.home,
	})
	if err != nil {
		i.t.Fatal(err)
	}
	// It waits up to twelve seconds for a sing-box to shut down, and five more for each process that it has to end.
	result, err := admin.Wait(pid, scaled(4*time.Minute))
	if err != nil {
		i.t.Fatal(err)
	}
	if !result.Exited {
		admin.Kill(pid)
		i.t.Fatalf("%s is still running after %v", filepath.Base(program), scaled(4*time.Minute))
	}
	return result.Code
}

func (i *installation) installer(folder string) string {
	i.t.Helper()
	found, _ := filepath.Glob(filepath.Join(binDir, folder, "go-sing-*-setup.exe"))
	if len(found) != 1 {
		i.t.Fatalf("run.sh builds go-sing's installer in %s: want one go-sing-*-setup.exe there, found %d",
			filepath.Join(binDir, folder), len(found))
	}
	return found[0]
}

// install runs the installer over whatever is on the machine and running; more is for its command line.
func (i *installation) install(folder string, more ...string) {
	i.t.Helper()
	program := i.installer(folder)
	version := appversion.Number
	if folder == setupOlderFolder {
		version = olderVersion
	}
	if want := "go-sing-" + version + "-setup.exe"; filepath.Base(program) != want {
		i.t.Errorf("the installer is named %s, want %s", filepath.Base(program), want)
	}
	bar.say("run go-sing's installer")
	if code := i.run(program, "install", more...); code != 0 {
		i.t.Fatalf("go-sing's installer ended with code %d", code)
	}
	if listed := i.version(); listed != version {
		i.t.Errorf("Windows lists go-sing with the version %q after its installer ran, want %s", listed, version)
	}
	// What go-sing needs on a machine without a graphics card, as beside every go-sing.exe of these tests.
	for _, name := range []string{"opengl32.dll", "libgallium_wgl.dll"} {
		if output, err := admin.Run("cmd.exe", "/C", "copy", "/Y", filepath.Join(binDir, name), filepath.Join(i.programs, name)); err != nil {
			i.t.Fatalf("copy %s into %s: %v: %s", name, i.programs, err, output)
		}
	}
}

// refused runs the installer where it must not install, and returns what it wrote into its log.
func (i *installation) refused(code int, more ...string) string {
	i.t.Helper()
	bar.say("run go-sing's installer, which should give up")
	if got := i.run(i.installer(setupFolder), "install", more...); got != code {
		i.t.Fatalf("go-sing's installer ended with code %d, want %d", got, code)
	}
	return i.said()
}

// said is the log of the installer or uninstaller that ran last.
func (i *installation) said() string {
	i.t.Helper()
	log, err := os.ReadFile(i.lastLog)
	if err != nil {
		i.t.Fatal(err)
	}
	return string(log)
}

// assertSaid checks that the installer or uninstaller told its user why it gave up: without its windows, what
// they would show is in its log.
func (i *installation) assertSaid(log string, lines ...string) {
	i.t.Helper()
	for _, line := range lines {
		if !strings.Contains(strings.ToLower(log), strings.ToLower(line)) {
			i.t.Errorf("%s does not say %q; it ends:\n%s", filepath.Base(i.lastLog), line, indent(lastLines(log, 14)))
		}
	}
}

// waitSaid is assertSaid for an uninstaller that removes go-sing: it hands its work to a copy of itself, and ends
// before that copy has done and said everything.
func (i *installation) waitSaid(lines ...string) {
	i.t.Helper()
	i.eventually("the uninstaller should say in "+filepath.Base(i.lastLog)+" what it did", 20*time.Second, func() (bool, string) {
		log := strings.ToLower(i.said())
		for _, line := range lines {
			if !strings.Contains(log, strings.ToLower(line)) {
				return false, fmt.Sprintf("it does not say %q; it ends:\n%s", line, indent(lastLines(i.said(), 14)))
			}
		}
		return true, ""
	})
}

// enter makes the installed go-sing the one that the scenario starts and looks at.
func (i *installation) enter() {
	i.dir, i.dataDir, i.current = i.programs, i.settings, true
}

// leave makes a go-sing in a folder of the user's the one that the scenario starts and looks at again.
func (i *installation) leave(dir string) {
	i.dir, i.dataDir, i.current = dir, filepath.Join(dir, dataDirName), false
}

// assertNothingInstalled is for an installer that gave up before it copied a file.
func (i *installation) assertNothingInstalled() {
	i.t.Helper()
	for _, path := range []string{i.programs, i.startMenu, i.desktop} {
		if _, err := os.Lstat(path); err == nil {
			i.t.Errorf("the installer made %s although it did not install", path)
		}
	}
	if i.listed() {
		i.t.Errorf("Windows lists go-sing among the installed apps although the installer did not install")
	}
}

// assertInstalled checks what must be in place for the installed go-sing to be started, and to be uninstalled.
func (i *installation) assertInstalled(version string) {
	i.t.Helper()
	for _, path := range []string{filepath.Join(i.programs, goSingExe), filepath.Join(i.programs, singBoxExe), filepath.Join(i.programs, "installed.txt"), i.uninstaller(), i.startMenu} {
		if _, err := os.Stat(path); err != nil {
			i.t.Errorf("%s is missing: %v", path, err)
		}
	}
	if listed := i.version(); listed != version {
		i.t.Errorf("Windows lists go-sing with the version %q, want %s", listed, version)
	}
}

func (i *installation) uninstall() {
	i.t.Helper()
	bar.say("run go-sing's uninstaller")
	if code := i.run(i.uninstaller(), "uninstall"); code != 0 {
		i.t.Fatalf("go-sing's uninstaller ended with code %d", code)
	}
}

// asAdmin reads a file that is closed to the tests.
func (i *installation) asAdmin(path string) string {
	i.t.Helper()
	text, err := admin.Run("cmd.exe", "/C", "type", path)
	if err != nil {
		i.t.Fatalf("read %s as administrator: %v: %s", path, err, text)
	}
	return text
}

func (i *installation) reportFailure() {
	if log, err := os.ReadFile(i.lastLog); err == nil {
		i.t.Logf("%s:\n%s", filepath.Base(i.lastLog), indent(lastLines(string(log), 30)))
	}
	if journal, err := admin.Run("cmd.exe", "/C", "type", filepath.Join(i.shared, "setup.log")); err == nil {
		i.t.Logf("setup.log, where go-sing says what it did for its installer:\n%s", indent(lastLines(journal, 30)))
	}
}

// entries lists what a folder holds, folders with a backslash at the end.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	names, err := listEntries(dir)
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func listEntries(dir string) ([]string, error) {
	found, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range found {
		name := entry.Name()
		if entry.IsDir() {
			name += `\`
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// waitHolds waits for the uninstaller to leave in go-sing's folder in Program Files only what it did not install. It
// does its work in a copy of itself, which may have the folder open as the test looks into it, as may a virus scanner.
func (i *installation) waitHolds(want string) {
	i.t.Helper()
	i.eventually("the uninstaller should remove what the installer put into Program Files", 15*time.Second, func() (bool, string) {
		found, err := listEntries(i.programs)
		if err != nil {
			return false, err.Error()
		}
		return strings.Join(found, " ") == want, "the folder holds " + strings.Join(found, " ")
	})
}

// assertRefused is for what a program without administrator rights must not be able to do.
func assertRefused(t *testing.T, what string, err error) {
	t.Helper()
	switch {
	case err == nil:
		t.Errorf("a program without administrator rights can %s", what)
	case !os.IsPermission(err):
		t.Errorf("Windows should refuse a program without administrator rights to %s, and the attempt failed otherwise: %v", what, err)
	}
}

// assertProgramsClosed checks that what go-sing runs with administrator rights is not a user's to change.
func (i *installation) assertProgramsClosed() {
	i.t.Helper()
	assertRefused(i.t, "make a file in "+i.programs, os.WriteFile(filepath.Join(i.programs, "version.dll"), []byte("x"), 0644))
	for _, name := range []string{singBoxExe, goSingExe, "installed.txt"} {
		path := filepath.Join(i.programs, name)
		file, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err == nil {
			file.Close()
		}
		assertRefused(i.t, "write to "+path, err)
		err = os.Rename(path, path+".moved")
		if err == nil {
			os.Rename(path+".moved", path)
		}
		assertRefused(i.t, "move "+path+" away", err)
	}
}

// assertSharedClosed checks go-sing's folder in ProgramData once the VPN has run: the user reads the log of their
// VPN, and can change nothing of what the process with administrator rights writes and reads there.
func (i *installation) assertSharedClosed() {
	i.t.Helper()
	logs, run := filepath.Join(i.shared, "logs"), filepath.Join(i.shared, "run")
	for _, dir := range []string{i.shared, logs} {
		assertRefused(i.t, "make a file in "+dir, os.WriteFile(filepath.Join(dir, "by-a-user.txt"), []byte("x"), 0644))
		assertRefused(i.t, "make a folder in "+dir, os.Mkdir(filepath.Join(dir, "by-a-user"), 0755))
	}
	log := i.singBoxLog()
	if _, err := os.ReadFile(log); err != nil {
		i.t.Errorf("the user cannot read the log of their own VPN: %v", err)
	}
	file, err := os.OpenFile(log, os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		file.Close()
	}
	assertRefused(i.t, "write to "+log, err)
	assertRefused(i.t, "remove "+log, os.Remove(log))
	err = os.Rename(logs, logs+".moved")
	if err == nil {
		os.Rename(logs+".moved", logs)
	}
	assertRefused(i.t, "move "+logs+" away", err)

	// The config names the user's servers and their passwords.
	_, err = os.ReadDir(run)
	assertRefused(i.t, "see what is in "+run, err)
	config := filepath.Join(run, i.user, "config.json")
	_, err = os.ReadFile(config)
	assertRefused(i.t, "read "+config, err)
	assertRefused(i.t, "replace "+config, os.WriteFile(config, []byte("{}"), 0644))
}

func TestInstallerPutsGoSingIntoProgramFiles(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	config := fakeConfig("installed", nil)
	delivery := s.release(installedVersion, fakebox)
	s.content.ServeJSON("/delivery", delivery)
	s.serveSubscription("default", config)

	i.install(setupFolder)
	i.enter()
	want := []string{"NOTICE.txt", goSingExe, "installed.txt", "libgallium_wgl.dll", `licenses\`, "opengl32.dll", singBoxExe, "unins000.dat", "unins000.exe"}
	sort.Strings(want)
	if found := entries(t, i.programs); strings.Join(found, " ") != strings.Join(want, " ") {
		t.Errorf("%s holds %v, want %v", i.programs, found, want)
	}
	if found, want := entries(t, filepath.Join(i.programs, "licenses")), "GPL-3.0.txt go-sing-LICENSE.txt sing-box-LICENSE.txt"; strings.Join(found, " ") != want {
		t.Errorf("the licences in %s are %v, want %s", i.programs, found, want)
	}
	if installed, _ := os.ReadFile(filepath.Join(i.programs, singBoxExe)); string(installed) != string(fakebox) {
		t.Errorf("the sing-box.exe in %s is not the one that the installer was built with", i.programs)
	}
	if notice, _ := os.ReadFile(filepath.Join(i.programs, "NOTICE.txt")); !strings.Contains(string(notice), "GNU General Public License") ||
		!strings.Contains(string(notice), "https://github.com/SagerNet/sing-box/tree/") {
		t.Errorf("NOTICE.txt does not name sing-box's licence and where its source is:\n%s", indent(string(notice)))
	}
	for _, shortcut := range []string{i.startMenu, i.desktop} {
		if _, err := os.Stat(shortcut); err != nil {
			t.Errorf("the installer made no shortcut %s", shortcut)
		}
	}
	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, uninstallKey, registry.QUERY_VALUE); err != nil {
		t.Errorf("Windows does not list go-sing among the installed apps: %v", err)
	} else {
		name, _, _ := key.GetStringValue("DisplayName")
		key.Close()
		if name != "go-sing" || i.version() != appversion.Number {
			t.Errorf("Windows lists go-sing as %q, version %q; want go-sing, version %s", name, i.version(), appversion.Number)
		}
	}
	i.assertProgramsClosed()

	app := s.launch()
	window := app.waitWindow(true, 30*time.Second)
	if want := windowTitle + " (v" + appversion.Number + ")"; window.Title != want {
		t.Errorf("the window's title is %q, want %q", window.Title, want)
	}
	state := app.waitForStart("Start", true)
	if state.URL != delivery.DefaultSubscriptionURL {
		t.Errorf("the URL field shows %q, want the default subscription %q", state.URL, delivery.DefaultSubscriptionURL)
	}
	if saved := s.savedAppConfig(); saved.SubscriptionURL != delivery.DefaultSubscriptionURL {
		t.Errorf("the settings in %s are %+v, want the default subscription", i.settings, saved)
	}
	if s.readData("config.json") != config {
		t.Errorf("config.json in %s holds %.80q, want the subscription's config", i.settings, s.readData("config.json"))
	}
	if _, err := os.Stat(filepath.Join(i.programs, dataDirName)); err == nil {
		t.Errorf("the installed go-sing made a folder %s beside its program", dataDirName)
	}
	if hits := s.content.Hits(s.archivePath(installedVersion)); hits != 0 {
		t.Errorf("the installed go-sing downloaded a sing-box %d times; it runs the one that came with it", hits)
	}

	app.mustPress("start")
	process := s.waitSingBoxRunning()
	app.waitRunning()
	if !process.Elevated {
		t.Errorf("sing-box runs without administrator rights, so it could not create its network device")
	}
	record := s.waitLaunches(1)[0]
	run := filepath.Join(i.shared, "run", i.user)
	if !samePath(record.ConfigPath, filepath.Join(run, "config.json")) || !samePath(record.WorkingDir, run) {
		t.Errorf("sing-box runs in %q with the config %q, want the folder %s and its config.json", record.WorkingDir, record.ConfigPath, run)
	}
	if got := i.asAdmin(record.ConfigPath); got != strings.TrimSpace(config) {
		t.Errorf("sing-box was given the config %.80q, want the subscription's", got)
	}
	app.waitForLog("VPN connection established", 15*time.Second)
	s.eventually("sing-box's log should be in ProgramData, for its user to read", 15*time.Second, func() (bool, string) {
		log, err := os.ReadFile(s.singBoxLog())
		return err == nil && strings.Contains(string(log), "sing-box started"), fmt.Sprintf("%s holds %.200q (%v)", s.singBoxLog(), log, err)
	})

	app.mustPress("stop")
	s.waitNoSingBox("Stop should end sing-box")
	assertNoErrorsLogged(t, app.waitForLog("VPN connection stopped", 15*time.Second).Logs)
	if reason := s.exitReason(record.PID); reason != "interrupt" {
		t.Errorf("sing-box was not asked to shut down: it ended by %q", reason)
	}
	i.assertSharedClosed()
}

// Only in Program Files is what go-sing runs with administrator rights safe from a program without them, so the
// installer takes no other folder, as an administrator could name one on its command line.
func TestInstallerKeepsToProgramFiles(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	elsewhere := filepath.Join(s.home, "elsewhere")

	i.assertSaid(i.refused(setupRefused, "/DIR="+elsewhere), "and into no other folder")
	for _, folder := range []string{elsewhere, i.shared} {
		if _, err := os.Lstat(folder); err == nil {
			t.Errorf("the installer made %s although it refused to install", folder)
		}
	}
	i.assertNothingInstalled()
}

// olderNote is the note that go-sing's installer leaves for go-sing's window.
type olderNote struct {
	Found []struct {
		Program string `json:"program"`
		User    string `json:"user"`
	} `json:"found"`
}

// assertTookOver checks what the installed go-sing made of the go-sing that the installer stopped in oldDir.
func (i *installation) assertTookOver(app *App, oldDir, subscription string) {
	i.t.Helper()
	state := app.waitForState("go-sing should take over the subscription of the go-sing that the installer stopped", 30*time.Second,
		func(state State) (bool, string) {
			return state.URL == subscription && i.savedAppConfig().SubscriptionURL == subscription,
				fmt.Sprintf("the URL field shows %q and the settings hold %+v, want %s", state.URL, i.savedAppConfig(), subscription)
		})
	for _, line := range []string{"Took over the subscription of the go-sing in " + oldDir, "Removed the go-sing that the installer stopped, " + filepath.Join(oldDir, goSingExe)} {
		if !strings.Contains(state.Logs, line) {
			i.t.Errorf("go-sing's log does not say %q:\n%s", line, indent(lastLines(state.Logs, 12)))
		}
	}
	// The user's own files beside the old go-sing stay, as the two libraries that these tests put there.
	if found, want := entries(i.t, oldDir), "libgallium_wgl.dll opengl32.dll"; strings.Join(found, " ") != want {
		i.t.Errorf("%s holds %v after the installed go-sing took over, want %s: go-sing.exe and %s removed, and nothing else",
			oldDir, found, want, dataDirName)
	}
}

func (i *installation) assertNoted(oldDir string) {
	i.t.Helper()
	i.assertNotedOf(oldDir, i.user)
}

// assertNotedOf checks that the installer noted the go-sing in oldDir as one of that user, by their security
// identifier, and no other.
func (i *installation) assertNotedOf(oldDir, user string) {
	i.t.Helper()
	data, err := os.ReadFile(filepath.Join(i.shared, "older.json"))
	if err != nil {
		i.t.Fatalf("the installer left no note about the go-sing that it stopped: %v", err)
	}
	var note olderNote
	if err := json.Unmarshal(data, &note); err != nil || len(note.Found) != 1 ||
		!samePath(note.Found[0].Program, filepath.Join(oldDir, goSingExe)) || note.Found[0].User != user {
		i.t.Fatalf("the installer's note is %s (%v), want the go-sing in %s of the user %s", data, err, oldDir, user)
	}
}

// placeRelease puts a go-sing as it was released into the scenario's folder, in place of the one that is built here.
func (s *scenario) placeRelease(name string) {
	s.t.Helper()
	program, err := os.ReadFile(filepath.Join(binDir, name))
	if err != nil {
		s.t.Fatalf("run.sh puts %s next to the test program: %v", name, err)
	}
	// The go-sing.exe in the folder can be a link to the one that the other tests run, which must stay as it is.
	target := filepath.Join(s.dir, goSingExe)
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(target, program, 0755); err != nil {
		s.t.Fatal(err)
	}
}

// TestInstallerTakesOverAGoSingThatRuns is the way of a user who has go-sing in a folder of their own, as every
// go-sing before the installer was kept: the VPN is up, and they run the installer.
func TestInstallerTakesOverAGoSingThatRuns(t *testing.T) {
	t.Run("the go-sing built here", func(t *testing.T) { testTakeOver(t, "") })
	t.Run("go-sing 1.2 as released", func(t *testing.T) { testTakeOver(t, release12Exe) })
}

func testTakeOver(t *testing.T, release string) {
	s := newScenario(t, false)
	i := newInstallation(s)
	config := fakeConfig("taken-over", nil)
	if release != "" {
		s.placeRelease(release)
	}
	older := s.installed(config)
	subscription := s.content.URL + "/sub/main"
	older.mustPress("start")
	record := s.waitLaunches(1)[0]
	// The line is the same in every go-sing; what the Start button reads while the VPN runs is not.
	older.waitForLog("VPN connection established", 20*time.Second)
	oldDir := s.dir

	i.install(setupFolder)
	if older.running() {
		t.Errorf("the go-sing in %s still runs after the installer", oldDir)
	}
	s.waitNoSingBox("the installer should stop the sing-box of the go-sing that ran")
	if reason := s.exitReason(record.PID); reason != "interrupt" {
		t.Errorf("the sing-box of the go-sing that ran was not asked to shut down: it ended by %q", reason)
	}
	s.assertNoGoSingLeft()
	i.assertNoted(oldDir)

	i.enter()
	app := s.launch()
	app.waitForStart("Start", true)
	i.assertTookOver(app, oldDir, subscription)
	if s.readData("config.json") != config {
		t.Errorf("config.json in %s holds %.80q, want the config of the go-sing that the installer stopped", i.settings, s.readData("config.json"))
	}
	if hits := s.content.Hits("/sub/default"); hits != 0 {
		t.Errorf("go-sing fetched the default subscription %d times, although it took one over", hits)
	}

	app.mustPress("start")
	if process := s.waitSingBoxRunning(); !process.Elevated {
		t.Errorf("sing-box runs without administrator rights")
	}
	app.waitRunning()
	app.mustPress("stop")
	s.waitNoSingBox("Stop should end sing-box")
	app.waitStopped()

	// The go-sing that was taken over is dealt with: the next start says nothing about it.
	app.quit(false)
	app.waitExit(30 * time.Second)
	again := s.launch()
	state := again.waitForStart("Start", true)
	if state.URL != subscription || strings.Contains(state.Logs, "the installer stopped") {
		t.Errorf("at its second start go-sing shows the subscription %q, want %q, and its log should not speak of the older go-sing:\n%s",
			state.URL, subscription, indent(lastLines(state.Logs, 8)))
	}
}

// TestInstallerReplacesGoSing11WithItsVPNUp is the way of a user of go-sing 1.1: the VPN is up, and they run the
// installer of the new go-sing. The installer is built as a release is, and brings the real sing-box.
func TestInstallerReplacesGoSing11WithItsVPNUp(t *testing.T) {
	u := newUpgrade(t, true)
	i := newInstallation(u.scenario)
	leftover := u.start11()
	u.waitTrafficFlows()
	oldDir := u.dir

	i.install(setupRealFolder)
	if processExists(u.pid11) {
		t.Errorf("go-sing 1.1 still runs after the installer")
	}
	if u.runs(leftover) {
		t.Errorf("the sing-box that go-sing 1.1 started still runs after the installer (pid %d)", leftover.PID)
	}
	i.assertNoted(oldDir)

	i.enter()
	u.tunnelScenario.app = u.launch()
	u.app.waitForStart("Start", true)
	i.assertTookOver(u.app, oldDir, u.main)
	if u.readData("config.json") != u.tunnel.SingBoxConfig() {
		t.Errorf("config.json in %s holds %.80q, want the config that go-sing 1.1 had", i.settings, u.readData("config.json"))
	}

	u.startAfterUpgrade()
	if running := u.singBoxes(); len(running) != 1 || !running[0].Elevated {
		t.Errorf("want one elevated sing-box from %s, got %+v", i.programs, running)
	}
	if others := processesNamed(t, singBoxExe); len(others) != 1 {
		t.Errorf("%d sing-box processes run, want only the one of the installed go-sing: %+v", len(others), others)
	}
	u.stop()
	if u.content.Hits("/sub/default") > 0 {
		t.Errorf("go-sing fetched the default subscription, although it took over the one of go-sing 1.1")
	}
	i.assertSharedClosed()
}

// A user of go-sing 1.1 may have quit it with the VPN up, which 1.1 leaves running. The installer ends that VPN, so
// that the installed go-sing can start its own, and takes nothing over: no go-sing ran, so none is noted, and 1.1's
// folder stays as it is. The user enters their subscription in the installed go-sing, as the README says.
func TestInstallerEndsTheVPNThatAQuitGoSing11Left(t *testing.T) {
	u := newUpgrade(t, true)
	i := newInstallation(u.scenario)
	leftover := u.start11()
	u.quit11()
	if !u.runs(leftover) {
		t.Fatalf("the sing-box that go-sing 1.1 started (pid %d) should outlive it", leftover.PID)
	}
	u.waitTrafficFlows()
	oldDir := u.dir
	held := strings.Join(entries(t, u.dataDir), " ")

	i.install(setupRealFolder)
	if u.runs(leftover) {
		t.Errorf("the sing-box that go-sing 1.1 left still runs after the installer (pid %d)", leftover.PID)
	}
	u.eventually("the address behind the VPN should be out of reach once the installer ended that sing-box", 20*time.Second, func() (bool, string) {
		body, err := fetch("http://"+tunnelWeb+"/", scaled(3*time.Second))
		return err != nil, "it still answers: " + body
	})
	if _, err := os.Stat(filepath.Join(i.shared, "older.json")); err == nil {
		t.Errorf("the installer noted a go-sing down that did not run: %s", i.asAdmin(filepath.Join(i.shared, "older.json")))
	}
	if _, err := os.Stat(filepath.Join(oldDir, goSingExe)); err != nil {
		t.Errorf("the installer removed go-sing 1.1 from %s: %v", oldDir, err)
	}
	if found := strings.Join(entries(t, u.dataDir), " "); found != held {
		t.Errorf("%s holds %q after the installer, and held %q before", u.dataDir, found, held)
	}

	fetched := u.content.Hits("/sub/main")
	i.enter()
	u.tunnelScenario.app = u.launch()
	state := u.app.waitForState("the installed go-sing should take the default subscription", 60*time.Second, func(state State) (bool, string) {
		return state.Button("start").Enabled && state.URL == u.byDefault && i.savedAppConfig().SubscriptionURL == u.byDefault,
			fmt.Sprintf("the URL field shows %q and the settings hold %+v, want %s", state.URL, i.savedAppConfig(), u.byDefault)
	})
	if strings.Contains(state.Logs, oldDir) || strings.Contains(state.Logs, "earlier go-sing started is still running") {
		t.Errorf("the installed go-sing speaks of go-sing 1.1 or of its sing-box:\n%s", indent(lastLines(state.Logs, 10)))
	}
	u.startAfterUpgrade()
	if running := u.singBoxes(); len(running) != 1 || !running[0].Elevated {
		t.Errorf("want one elevated sing-box from %s, got %+v", i.programs, running)
	}
	if others := processesNamed(t, singBoxExe); len(others) != 1 {
		t.Errorf("%d sing-box processes run, want only the one of the installed go-sing: %+v", len(others), others)
	}
	u.stop()
	if hits := u.content.Hits("/sub/main") - fetched; hits > 0 {
		t.Errorf("the installed go-sing fetched the subscription of go-sing 1.1 %d times, which it was not to know of", hits)
	}
}

// TestInstallerUpgradesAGoSingThatRuns is the way of a user who has an earlier version installed: the VPN is up,
// and they run the installer of the new one.
func TestInstallerUpgradesAGoSingThatRuns(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	config := fakeConfig("upgraded", nil)
	// Without a default subscription, the user types their own in.
	delivery := s.release(installedVersion, fakebox)
	delivery.DefaultSubscriptionURL = ""
	s.content.ServeJSON("/delivery", delivery)
	subscription := s.serveSubscription("main", config)

	// The user of the earlier version wanted no shortcut on the desktop.
	i.install(setupOlderFolder, "/MERGETASKS=!desktopicon")
	i.enter()
	i.assertInstalled(olderVersion)
	if _, err := os.Lstat(i.desktop); err == nil {
		t.Fatalf("the installer made the shortcut %s although it was told to make none", i.desktop)
	}
	singBox := filepath.Join(i.programs, singBoxExe)
	if installed, _ := os.ReadFile(singBox); string(installed) != string(fakeVariant(olderSingBox)) {
		t.Fatalf("the sing-box.exe in %s is not the one that the installer of %s was built with", i.programs, olderVersion)
	}
	app := s.launch()
	app.waitForStart("No Config", false)
	app.typeURL(subscription)
	app.mustPress("Update Config")
	app.waitForStart("Start", true)
	app.mustPress("start")
	first := s.waitLaunches(1)[0]
	app.waitRunning()
	app.waitForLog("VPN connection established", 15*time.Second)
	// What sing-box has written by now is the log of the session before the upgrade.
	var before []byte
	s.eventually("sing-box's log should be in ProgramData", 15*time.Second, func() (bool, string) {
		before, _ = os.ReadFile(s.singBoxLog())
		return strings.Contains(string(before), "sing-box started"), fmt.Sprintf("%s holds %.200q", s.singBoxLog(), before)
	})

	i.install(setupFolder)
	if app.running() {
		t.Errorf("the installed go-sing still runs after the installer ran again")
	}
	s.waitNoSingBox("the installer should stop the sing-box of the go-sing that it replaces")
	if reason := s.exitReason(first.PID); reason != "interrupt" {
		t.Errorf("the sing-box of the go-sing that ran was not asked to shut down: it ended by %q", reason)
	}
	s.assertNoGoSingLeft()
	if _, err := os.Stat(filepath.Join(i.shared, "older.json")); err == nil {
		t.Errorf("the installer noted an installed go-sing down as one to take over: %s", i.asAdmin(filepath.Join(i.shared, "older.json")))
	}
	i.assertInstalled(appversion.Number)
	if installed, _ := os.ReadFile(singBox); string(installed) != string(fakebox) {
		t.Errorf("the sing-box.exe in %s is not the one that the new installer brings", i.programs)
	}
	if _, err := os.Lstat(i.desktop); err == nil {
		t.Errorf("the upgrade made the shortcut %s, which the user did not want when they installed go-sing", i.desktop)
	}
	// The folder in ProgramData is go-sing's own, so the installer keeps it, and the logs in it.
	if aside, _ := filepath.Glob(i.shared + ".untrusted-*"); len(aside) != 0 {
		t.Errorf("the upgrade moved go-sing's own folder in ProgramData aside: %v", aside)
	}
	if kept, err := os.ReadFile(s.singBoxLog()); err != nil || !strings.HasPrefix(string(kept), string(before)) {
		t.Errorf("sing-box's log from before the upgrade is gone from %s (%v): it holds %.200q", s.singBoxLog(), err, kept)
	}

	again := s.launch()
	state := again.waitForStart("Start", true)
	if state.URL != subscription || s.readData("config.json") != config {
		t.Errorf("after the upgrade the URL field shows %q and config.json holds %.80q, want the subscription %s and its config",
			state.URL, s.readData("config.json"), subscription)
	}
	again.mustPress("start")
	for _, record := range s.waitLaunches(2) {
		if want := int64(len(fakebox)); record.PID != first.PID && record.ExeSize != want {
			t.Errorf("after the upgrade go-sing ran a sing-box.exe of %d bytes, want the new one of %d", record.ExeSize, want)
		}
	}
	again.waitRunning()
	again.mustPress("stop")
	s.waitNoSingBox("Stop should end sing-box")
	again.waitStopped()
}

// The installer stops the go-sings that run, and knows of no others. A go-sing that does not run stays as it is:
// the installed one takes nothing from it, and it goes on working beside the installed one, also while that one is
// uninstalled.
func TestInstallerAndUninstallerLeaveAGoSingElsewhereAlone(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	config := fakeConfig("elsewhere", nil)
	elsewhere := s.installed(config)
	own := s.content.URL + "/sub/main"
	byDefault := s.serveSubscription("default", fakeConfig("by-default", nil))
	elsewhere.quit(false)
	elsewhere.waitExit(30 * time.Second)
	ownDir := s.dir
	held := strings.Join(entries(t, s.dataDir), " ")

	i.install(setupFolder)
	if _, err := os.Stat(filepath.Join(i.shared, "older.json")); err == nil {
		t.Errorf("the installer noted a go-sing down that did not run: %s", i.asAdmin(filepath.Join(i.shared, "older.json")))
	}
	i.enter()
	app := s.launch()
	state := app.waitForState("the installed go-sing should take the default subscription", 60*time.Second, func(state State) (bool, string) {
		return state.Button("start").Enabled && state.URL == byDefault && i.savedAppConfig().SubscriptionURL == byDefault,
			fmt.Sprintf("the URL field shows %q and the settings hold %+v, want %s", state.URL, i.savedAppConfig(), byDefault)
	})
	if strings.Contains(state.Logs, ownDir) {
		t.Errorf("the installed go-sing speaks of the go-sing in %s, which is not its own to deal with:\n%s", ownDir, indent(lastLines(state.Logs, 10)))
	}
	app.quit(false)
	app.waitExit(30 * time.Second)

	i.leave(ownDir)
	if found := strings.Join(entries(t, s.dataDir), " "); found != held {
		t.Errorf("%s holds %q after go-sing was installed, and held %q before", s.dataDir, found, held)
	}
	if saved := s.savedAppConfig(); saved.SubscriptionURL != own || s.readData("config.json") != config {
		t.Errorf("the settings in %s are %+v after go-sing was installed, want the subscription %s and its config", s.dataDir, saved, own)
	}
	elsewhere = s.launch()
	if state := elsewhere.waitForStart("Start", true); state.URL != own {
		t.Errorf("the go-sing in %s shows the subscription %q after go-sing was installed, want its own %s", ownDir, state.URL, own)
	}
	elsewhere.mustPress("start")
	record := s.waitLaunches(1)[0]
	elsewhere.waitRunning()

	i.uninstall()
	if i.listed() {
		t.Errorf("Windows still lists go-sing among the installed apps")
	}
	if _, err := os.Lstat(filepath.Join(i.programs, goSingExe)); err == nil {
		t.Errorf("the uninstaller left %s", filepath.Join(i.programs, goSingExe))
	}
	// The go-sing elsewhere and its sing-box are none of the uninstaller's.
	if !elsewhere.running() {
		t.Fatalf("the uninstaller ended the go-sing in %s, which it had not installed: %s", ownDir, elsewhere.exitReason())
	}
	if running := s.singBoxes(); len(running) != 1 || int(running[0].PID) != record.PID {
		t.Errorf("the uninstaller ended the sing-box of the go-sing in %s: %+v run, want pid %d", ownDir, running, record.PID)
	}
	elsewhere.waitRunning()
	elsewhere.mustPress("stop")
	s.waitNoSingBox("Stop should end sing-box")
	elsewhere.waitStopped()
	if reason := s.exitReason(record.PID); reason != "interrupt" {
		t.Errorf("sing-box was not asked to shut down: it ended by %q", reason)
	}
}

// A virus scanner may take sing-box.exe away. The installed go-sing fetches none: it says that the installer puts
// it back, which the installer then does.
func TestInstallerRepairsAGoSingWithoutSingBox(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	s.serveSubscription("default", fakeConfig("repaired", nil))

	i.install(setupFolder)
	i.enter()
	app := s.launch()
	app.waitForStart("Start", true)
	singBox := filepath.Join(i.programs, singBoxExe)
	if output, err := admin.Run("cmd.exe", "/C", "del", "/F", "/Q", singBox); err != nil {
		t.Fatalf("remove %s as administrator: %v: %s", singBox, err, output)
	}
	app.waitForStart("Reinstall go-sing", false)
	app.waitForLog("Install go-sing again to put it back", 15*time.Second)
	s.picture()
	time.Sleep(scaled(8 * time.Second))
	if hits := s.content.Hits(s.archivePath(installedVersion)); hits != 0 {
		t.Errorf("the installed go-sing downloaded a sing-box %d times; only its installer puts one into %s", hits, i.programs)
	}

	i.install(setupFolder)
	s.assertNoGoSingLeft()
	again := s.launch()
	again.waitForStart("Start", true)
	again.mustPress("start")
	s.waitSingBoxRunning()
	again.waitRunning()
}

func TestUninstallerRemovesGoSing(t *testing.T) {
	s := newScenario(t, false)
	i := newInstallation(s)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	s.serveSubscription("default", fakeConfig("uninstalled", nil))

	i.install(setupFolder)
	i.enter()
	app := s.launch()
	app.waitForStart("Start", true)
	app.mustPress("start")
	record := s.waitLaunches(1)[0]
	app.waitRunning()
	// What is not go-sing's in the folder of its settings is not the uninstaller's to remove.
	if err := os.WriteFile(filepath.Join(i.settings, "notes of the user.txt"), []byte("kept"), 0644); err != nil {
		t.Fatal(err)
	}

	i.uninstall()
	if app.running() {
		t.Errorf("go-sing still runs after it was uninstalled")
	}
	s.waitNoSingBox("the uninstaller should stop sing-box")
	if reason := s.exitReason(record.PID); reason != "interrupt" {
		t.Errorf("sing-box was not asked to shut down: it ended by %q", reason)
	}
	s.assertNoGoSingLeft()
	// The uninstaller leaves what it did not install: the two libraries of these tests, and the stand-in's records.
	i.waitHolds(`fakebox\ libgallium_wgl.dll opengl32.dll`)
	if _, err := os.Lstat(i.shared); err == nil {
		t.Errorf("%s is still there: %v", i.shared, entries(t, i.shared))
	}
	if found := strings.Join(entries(t, i.settings), " "); found != "notes of the user.txt" {
		t.Errorf("%s holds %q, want only the file that is not go-sing's", i.settings, found)
	}
	for _, shortcut := range []string{i.startMenu, i.desktop} {
		if _, err := os.Lstat(shortcut); err == nil {
			t.Errorf("the shortcut %s is still there", shortcut)
		}
	}
	if i.listed() {
		t.Errorf("Windows still lists go-sing among the installed apps")
	}
}

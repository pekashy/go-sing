//go:build windows

package e2e

import (
	"fmt"
	"go-sing/internal/appversion"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFirstRunSetsEverythingUp(t *testing.T) {
	s := newScenario(t, false)
	const version = "2.0.0-e2e"
	config := fakeConfig("first-run", nil)
	delivery := s.release(version, fakebox)
	s.content.ServeJSON("/delivery", delivery)
	s.serveSubscription("default", config)

	app := s.launch()
	window := app.waitWindow(true, 30*time.Second)
	if want := windowTitle + " (v" + appversion.Number + ")"; window.Title != want {
		t.Errorf("the window's title is %q, want %q", window.Title, want)
	}
	s.waitInstalled(fakebox, "sing-box should be downloaded and unpacked")
	s.eventually("config.json should hold the subscription's config", 30*time.Second, func() (bool, string) {
		return s.readData("config.json") == config, fmt.Sprintf("it holds %.80q", s.readData("config.json"))
	})
	state := app.waitForStart("Start", true)

	if state.URL != delivery.DefaultSubscriptionURL {
		t.Errorf("the URL field shows %q, want the default subscription %q", state.URL, delivery.DefaultSubscriptionURL)
	}
	if s.readData(singBoxExe) != string(fakebox) {
		t.Errorf("the installed sing-box.exe is not the one from the archive")
	}
	if s.readData("sing-box-license") == "" {
		t.Errorf("the sing-box licence was not saved")
	}
	if _, err := os.Stat(filepath.Join(s.dataDir, "sing-box.zip")); err == nil {
		t.Errorf("the downloaded archive was left behind")
	}
	if saved := s.savedAppConfig(); saved.SubscriptionURL != delivery.DefaultSubscriptionURL || saved.CurrentSingBoxVersion != version {
		t.Errorf("saved settings are %+v, want the default subscription and version %s", saved, version)
	}
	app.waitForState("the window should show the config", 15*time.Second, func(state State) (bool, string) {
		return strings.Contains(state.Config, "first-run"), "it shows: " + state.Config
	})

	time.Sleep(scaled(12 * time.Second))
	if hits := s.content.Hits(s.archivePath(version)); hits != 1 {
		t.Errorf("sing-box was downloaded %d times, want once", hits)
	}

	app.mustPress("start")
	s.waitSingBoxRunning()
	app.waitRunning()
}

func TestWindowOpensAlthoughDeliveryServerIsSilent(t *testing.T) {
	s := newScenario(t, false)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	// A server that accepts the connection and never answers: what a filtered network looks like.
	s.content.Handle("/delivery", serveHang(release))

	app := s.launch()
	window := app.waitWindow(true, 15*time.Second)
	if *flagRecord {
		// Windows writes "Not Responding" on a window only after a click that the window did not take, and takes it away once the cleanup above lets the server go.
		time.Sleep(scaled(3 * time.Second))
		if origin, err := user.ClientOrigin(window.Handle); err == nil {
			user.Click(window.Handle, origin.X+200, origin.Y-12)
		}
		time.Sleep(scaled(7 * time.Second))
		s.picture()
	}
	// A look waits up to three seconds for the window to take a message, so seven here give the window ten.
	s.eventually("the window should react", 7*time.Second, app.responsive)
	s.pictureAlways()
}

func TestSilentDeliveryServerDoesNotFreezeGoSing(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		s.content.Handle("/delivery", serveHang(release))
		config := fakeConfig("silent-delivery", nil)
		s.install(fakebox, installedVersion, s.serveSubscription("main", config), config)

		app := s.launch()
		app.waitWindow(true, 15*time.Second)
		// sing-box and its config are on the disk; nothing here should wait for the network.
		app.waitForState("Start should be usable with sing-box already installed", 15*time.Second, func(state State) (bool, string) {
			button := state.Button("start")
			return button.Text == "Start" && button.Enabled, fmt.Sprintf("it reads %q, enabled=%v", button.Text, button.Enabled)
		})

		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()
		s.throughout("go-sing should stay responsive while the delivery server is silent", 12*time.Second, app.responsive)
		app.mustPress("stop")
		s.waitNoSingBox("Stop should end sing-box")
		app.waitStopped()
	})
}

func TestInstalledGoSingWorksWithoutDeliveryServer(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		s.deliveryURL = fmt.Sprintf("http://127.0.0.1:%d/delivery", freePort(t))
		config := fakeConfig("no-delivery", nil)
		s.install(fakebox, installedVersion, s.serveSubscription("main", config), config)

		app := s.launch()
		app.waitForStart("Start", true)
		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()

		time.Sleep(scaled(30 * time.Second))
		if warnings := strings.Count(app.logs(), "Could not fetch delivery config"); warnings > 2 {
			t.Errorf("in half a minute the log window got the same delivery warning %d times", warnings)
		}
	})
}

func TestSecondLaunchBringsBackTheHiddenWindow(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("second-launch", nil))
	window := app.waitWindow(true, 20*time.Second)
	if err := admin.CloseWindow(window.Handle); err != nil {
		t.Fatal(err)
	}
	app.waitWindow(false, 10*time.Second)

	// The user cannot see the window, so they start go-sing again.
	second := s.launchAnother()
	if code := second.waitExit(20 * time.Second); code != 0 {
		t.Errorf("the second go-sing exited with code %d, want 0", code)
	}
	app.waitWindow(true, 10*time.Second)
	if count := len(processesNamed(t, goSingExe)); count != 1 {
		t.Errorf("%d go-sing processes run, want one", count)
	}
	if ok, detail := app.responsive(); !ok {
		t.Error(detail)
	}
}

// TestSecondLaunchReachesAGoSingRunAsAdministrator covers the pair that Windows
// keeps apart: the hidden go-sing was started with "Run as administrator", and the
// one the user starts now, by a double click, was not.
func TestSecondLaunchReachesAGoSingRunAsAdministrator(t *testing.T) {
	s := newScenario(t, true)
	app := s.installed(fakeConfig("second-launch-elevated", nil))
	window := app.waitWindow(true, 20*time.Second)
	if err := admin.CloseWindow(window.Handle); err != nil {
		t.Fatal(err)
	}
	app.waitWindow(false, 10*time.Second)

	second := s.launchAs(false)
	if code := second.waitExit(20 * time.Second); code != 0 {
		t.Errorf("the second go-sing exited with code %d, want 0", code)
	}
	app.waitWindow(true, 10*time.Second)
	if count := len(processesNamed(t, goSingExe)); count != 1 {
		t.Errorf("%d go-sing processes run, want one", count)
	}
}

func TestSecondLaunchWhileTheWindowIsOpen(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("second-launch", nil))
	app.waitWindow(true, 20*time.Second)

	second := s.launchAnother()
	if code := second.waitExit(20 * time.Second); code != 0 {
		t.Errorf("the second go-sing exited with code %d, want 0", code)
	}
	app.waitWindow(true, 5*time.Second)
	if count := len(processesNamed(t, goSingExe)); count != 1 {
		t.Errorf("%d go-sing processes run, want one", count)
	}
}

func TestSecondLaunchRestoresAMinimisedWindow(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("second-launch-minimised", nil))
	window := app.waitWindow(true, 20*time.Second)
	if err := admin.MinimizeWindow(window.Handle); err != nil {
		t.Fatal(err)
	}
	s.eventually("the window should be minimised", 10*time.Second, func() (bool, string) {
		now, _ := app.window()
		return now.Minimised, "it is not"
	})

	second := s.launchAnother()
	if code := second.waitExit(20 * time.Second); code != 0 {
		t.Errorf("the second go-sing exited with code %d, want 0", code)
	}
	s.eventually("the second launch should bring the minimised window back", 10*time.Second, func() (bool, string) {
		now, found := app.window()
		return found && now.Visible && !now.Minimised, fmt.Sprintf("visible=%v, minimised=%v", now.Visible, now.Minimised)
	})
}

func TestStartsAlthoughAnotherProgramUsesPort29582(t *testing.T) {
	// go-sing 1.1 recognises a running copy of itself by this TCP port being taken.
	listener, err := net.Listen("tcp", "127.0.0.1:29582")
	if err != nil {
		t.Skipf("port 29582 cannot be taken on this machine: %v", err)
	}
	defer listener.Close()

	s := newScenario(t, false)
	config := fakeConfig("port-taken", nil)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	s.install(fakebox, installedVersion, s.serveSubscription("main", config), config)

	app := s.launch()
	s.eventually("go-sing should open its window", 20*time.Second, func() (bool, string) {
		if !app.running() {
			return false, "go-sing exited at once, without a word"
		}
		window, ok := app.window()
		return ok && window.Visible, "no visible window yet"
	})
	if *flagRecord {
		// The window is on the screen a moment before anything is drawn in it.
		app.waitForLog("Application started", 20*time.Second)
		s.picture()
	}
}

func testOddFolder(t *testing.T, kind dirKind) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenarioIn(t, elevated, kind)
		line := "hello-from-sing-box-" + randomToken()
		app := s.installed(fakeConfig("odd-folder", map[string]any{"stderr": []string{"INFO[0000] " + line}}))

		app.mustPress("start")
		record := s.waitLaunches(1)[0]
		if !samePath(record.ConfigPath, filepath.Join(s.dataDir, "config.json")) {
			t.Errorf("sing-box was given the config %q, want the one in %s", record.ConfigPath, s.dataDir)
		}
		if !samePath(record.WorkingDir, s.dir) {
			t.Errorf("sing-box runs in %q, want go-sing's folder %q", record.WorkingDir, s.dir)
		}
		s.waitSingBoxRunning()
		app.waitRunning()
		app.waitForLog(line, 20*time.Second)
		s.picture()

		app.mustPress("stop")
		s.waitNoSingBox("Stop should end sing-box")
		app.waitStopped()
	})
}

func TestFolderWithSpacesAndCyrillic(t *testing.T) { testOddFolder(t, oddDir) }

func TestRootOfADrive(t *testing.T) {
	if _, err := os.Stat(rootDrive); err != nil {
		t.Skipf("this machine has no %s drive to test on", rootDrive)
	}
	testOddFolder(t, rootDir)
}

func TestEmptySettingsFileIsRepaired(t *testing.T) {
	s := newScenario(t, false)
	config := fakeConfig("settings", nil)
	delivery := s.release(installedVersion, fakebox)
	s.content.ServeJSON("/delivery", delivery)
	s.serveSubscription("default", config)
	s.install(fakebox, installedVersion, "", config)
	// What a power cut in the middle of saving the settings leaves behind.
	s.writeData("app_config.json", nil)

	app := s.launch()
	app.waitForState("the URL field should fall back to the default subscription", 30*time.Second, func(state State) (bool, string) {
		return state.URL == delivery.DefaultSubscriptionURL, fmt.Sprintf("it shows %q", state.URL)
	})
	s.eventually("the settings file should be valid again", 60*time.Second, func() (bool, string) {
		saved := s.savedAppConfig()
		return saved.SubscriptionURL == delivery.DefaultSubscriptionURL && saved.CurrentSingBoxVersion == installedVersion,
			fmt.Sprintf("it holds %q", s.readData("app_config.json"))
	})
	app.waitForStart("Start", true)
}

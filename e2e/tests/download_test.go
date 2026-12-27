//go:build windows

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The tests in this file are about how go-sing gets sing-box.exe: the delivery
// config that says which build to use, the download, and updates.

func (s *scenario) waitInstalled(exe []byte, why string) {
	s.t.Helper()
	s.eventually(why, 90*time.Second, func() (bool, string) {
		installed := s.readData(singBoxExe)
		return installed == string(exe), fmt.Sprintf("sing-box.exe has %d bytes, the expected build has %d", len(installed), len(exe))
	})
}

func TestNewSingBoxVersionIsInstalledAtLaunch(t *testing.T) {
	s := newScenario(t, false)
	const newVersion = "9.9.9-e2e"
	newer := fakeVariant("newer")
	config := fakeConfig("update", nil)
	s.content.ServeJSON("/delivery", s.release(newVersion, newer))
	s.install(fakebox, installedVersion, s.serveSubscription("main", config), config)

	app := s.launch()
	s.waitInstalled(newer, "the sing-box build named by the delivery config should replace the installed one")
	s.eventually("the new version should be recorded", 15*time.Second, func() (bool, string) {
		return s.savedAppConfig().CurrentSingBoxVersion == newVersion, "recorded: " + s.savedAppConfig().CurrentSingBoxVersion
	})

	app.waitForStart("Start", true)
	app.mustPress("start")
	if record := s.waitLaunches(1)[0]; record.ExeSize != int64(len(newer)) {
		t.Errorf("the sing-box that was started is not the new build")
	}

	time.Sleep(scaled(12 * time.Second))
	if hits := s.content.Hits(s.archivePath(newVersion)); hits != 1 {
		t.Errorf("the new sing-box was downloaded %d times, want once", hits)
	}
}

func TestUpdateWaitsForTheVPNToStop(t *testing.T) {
	s := newScenario(t, false)
	const newVersion = "9.9.9-e2e"
	newer := fakeVariant("newer")
	config := fakeConfig("update-while-running", nil)
	delivery, _ := json.Marshal(s.release(newVersion, newer))
	// The delivery server answers only once the VPN runs, so go-sing learns of the
	// update at a moment when it cannot replace sing-box.exe.
	vpnRuns := make(chan struct{})
	s.content.Handle("/delivery", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-vpnRuns:
			serveBytes(delivery, "application/json")(w, r)
		case <-r.Context().Done():
		}
	})
	s.install(fakebox, installedVersion, s.serveSubscription("main", config), config)

	app := s.launch()
	app.waitForState("Start should be usable with sing-box already installed", 15*time.Second, func(state State) (bool, string) {
		button := state.Button("start")
		return button.Text == "Start" && button.Enabled, fmt.Sprintf("it reads %q, enabled=%v", button.Text, button.Enabled)
	})
	app.mustPress("start")
	process := s.waitSingBoxRunning()
	app.waitRunning()

	close(vpnRuns)
	s.eventually("go-sing should learn of the new version and fetch it", 100*time.Second, func() (bool, string) {
		return s.content.Hits(s.archivePath(newVersion)) > 0, "the new archive was not requested"
	})
	s.throughout("the running VPN should not be disturbed by the update", 12*time.Second, func() (bool, string) {
		running := s.singBoxes()
		if len(running) != 1 || running[0].PID != process.PID {
			return false, "the sing-box that was running is gone"
		}
		state, err := app.State()
		if err != nil {
			return false, err.Error()
		}
		return state.Button("stop").Enabled, "Stop is disabled although the VPN runs"
	})
	if hits := s.content.Hits(s.archivePath(newVersion)); hits > 1 {
		t.Errorf("while it could not install the update, go-sing downloaded it %d times", hits)
	}

	app.mustPress("stop")
	s.waitNoSingBox("Stop should end sing-box")
	s.waitInstalled(newer, "once the VPN is stopped the new sing-box should be installed")
	app.waitForStart("Start", true)
	app.mustPress("start")
	if records := s.waitLaunches(2); records[0].ExeSize == records[1].ExeSize {
		t.Errorf("after the update the old sing-box build was started again")
	}
}

func TestDeliveryConfigIsNotFetchedAllTheTime(t *testing.T) {
	s := newScenario(t, false)
	s.installed(fakeConfig("polling", nil))
	time.Sleep(scaled(5 * time.Second))

	since := time.Now()
	const period = 40 * time.Second
	time.Sleep(period)
	if hits := s.content.HitsSince("/delivery", since); hits > 1 {
		t.Errorf("go-sing fetched its delivery config %d times in %v of doing nothing", hits, period)
	}
}

func TestInterruptedDownloadIsRetried(t *testing.T) {
	s := newScenario(t, false)
	const version = "2.0.0-e2e"
	delivery := s.release(version, fakebox)
	archive := makeZip(delivery.InArchiveExecPath, fakebox)
	var attempts atomic.Int32
	s.content.Handle(s.archivePath(version), func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) <= 2 {
			serveCutOff(archive, len(archive)/2)(w, r)
			return
		}
		serveBytes(archive, "application/zip")(w, r)
	})
	s.content.ServeJSON("/delivery", delivery)
	s.serveSubscription("default", fakeConfig("interrupted", nil))

	app := s.launch()
	app.waitForStart("Downloading...", false)
	s.eventually("the download should succeed once the server stops breaking it off", 120*time.Second, func() (bool, string) {
		state, err := app.State()
		if err != nil {
			return false, err.Error()
		}
		installed := s.readData(singBoxExe)
		if state.Button("start").Enabled && installed != string(fakebox) {
			t.Fatalf("Start is offered while sing-box.exe is incomplete (%d of %d bytes)", len(installed), len(fakebox))
		}
		return installed == string(fakebox) && state.Button("start").Enabled,
			fmt.Sprintf("after %d attempts sing-box.exe has %d bytes", attempts.Load(), len(installed))
	})
	app.mustPress("start")
	s.waitSingBoxRunning()
}

// TestStartIsNotOfferedBeforeSingBoxIsInstalled looks at the first moments of a
// first run, when there is nothing yet that Start could start.
func TestStartIsNotOfferedBeforeSingBoxIsInstalled(t *testing.T) {
	s := newScenario(t, false)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s.content.ServeJSON("/delivery", s.release("2.0.0-e2e", fakebox))
	s.content.Handle(s.archivePath("2.0.0-e2e"), serveHang(release))
	s.serveSubscription("default", fakeConfig("not-yet", nil))

	app := s.launch()
	app.waitWindow(true, 30*time.Second)
	s.throughout("with no sing-box installed", 6*time.Second, func() (bool, string) {
		state, err := app.State()
		if err != nil {
			return true, ""
		}
		if state.Button("start").Enabled || state.TrayItem("Start VPN").Enabled {
			return false, "Start can be pressed"
		}
		return !state.Button("stop").Enabled, "Stop can be pressed"
	})
}

func TestHalfWrittenSingBoxIsReplaced(t *testing.T) {
	s := newScenario(t, false)
	config := fakeConfig("half-written", nil)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	// What go-sing 1.1 leaves when it is closed while it unpacks sing-box: a partial
	// file, with the version already written down as installed.
	s.install(fakebox[:len(fakebox)/3], installedVersion, s.serveSubscription("main", config), config)

	app := s.launch()
	s.waitInstalled(fakebox, "a sing-box.exe that cannot run should be downloaded again")
	app.waitForStart("Start", true)
	app.mustPress("start")
	s.waitSingBoxRunning()
	app.waitRunning()
}

// TestSingBoxThatIsTakenAwayIsFetchedAgain is about a virus scanner that removes
// sing-box.exe while go-sing runs.
func TestSingBoxThatIsTakenAwayIsFetchedAgain(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("taken-away", nil))
	fetched := s.content.Hits(s.archivePath(installedVersion))

	s.eventually("sing-box.exe should let itself be removed", 20*time.Second, func() (bool, string) {
		err := os.Remove(filepath.Join(s.dataDir, singBoxExe))
		return err == nil, fmt.Sprint(err)
	})
	s.waitInstalled(fakebox, "a sing-box.exe that was taken away should be downloaded again")
	if hits := s.content.Hits(s.archivePath(installedVersion)); hits != fetched+1 {
		t.Errorf("the archive was fetched %d more times, want once", hits-fetched)
	}
	app.waitForStart("Start", true)
	app.mustPress("start")
	s.waitSingBoxRunning()
	app.waitRunning()
}

func TestFirstRunSurvivesDeliveryOutage(t *testing.T) {
	s := newScenario(t, false)
	s.content.Handle("/delivery", serveStatus(http.StatusServiceUnavailable))
	s.serveSubscription("default", fakeConfig("outage", nil))

	app := s.launch()
	app.waitWindow(true, 20*time.Second)
	app.waitForStart("Downloading...", false)
	s.throughout("go-sing should stay responsive while its delivery server is down", 8*time.Second, app.responsive)

	s.content.ServeJSON("/delivery", s.release("2.0.0-e2e", fakebox))
	s.waitInstalled(fakebox, "sing-box should be installed once the delivery server is back")
	app.waitForStart("Start", true)
}

func TestArchiveWithoutSingBoxIsReported(t *testing.T) {
	s := newScenario(t, false)
	const version = "2.0.0-e2e"
	delivery := s.release(version, fakebox)
	wrong := delivery
	wrong.InArchiveExecPath = "somewhere-else/" + singBoxExe
	s.content.ServeJSON("/delivery", wrong)
	s.serveSubscription("default", fakeConfig("wrong-archive", nil))

	app := s.launch()
	app.waitForState("the log window should say that the archive has no sing-box.exe", 40*time.Second, func(state State) (bool, string) {
		return strings.Contains(state.Logs, "not found in"), "it shows:\n" + indent(lastLines(state.Logs, 8))
	})
	if _, err := os.Stat(filepath.Join(s.dataDir, singBoxExe)); err == nil {
		t.Errorf("a sing-box.exe appeared although the archive did not contain the expected one")
	}
	if state := app.waitForStart("Downloading...", false); state.Button("stop").Enabled {
		t.Errorf("Stop is enabled with nothing running")
	}

	s.content.ServeJSON("/delivery", delivery)
	s.waitInstalled(fakebox, "sing-box should be installed once the delivery config is corrected")
	app.waitForStart("Start", true)
}

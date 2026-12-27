//go:build windows

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The tests in this file are about the ways go-sing's window and go-sing itself
// can go away: the close button, the two Quit commands, and being killed.

func TestCloseButtonHidesTheWindow(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("close", nil))
		window := app.waitWindow(true, 20*time.Second)
		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()

		if err := admin.CloseWindow(window.Handle); err != nil {
			t.Fatal(err)
		}
		app.waitWindow(false, 10*time.Second)
		s.throughout("go-sing and the VPN should carry on behind the hidden window", 4*time.Second, func() (bool, string) {
			if !app.running() {
				return false, "go-sing exited"
			}
			return len(s.singBoxes()) == 1, fmt.Sprintf("%d sing-box processes run", len(s.singBoxes()))
		})

		if !app.choose("Show") {
			t.Fatal("the tray menu's Show is greyed out")
		}
		app.waitWindow(true, 10*time.Second)
		if ok, detail := app.responsive(); !ok {
			t.Errorf("after the window came back: %s", detail)
		}
		app.waitRunning()
	})
}

func (s *scenario) assertNoGoSingLeft() {
	s.t.Helper()
	s.eventually("no go-sing process should be left", 10*time.Second, func() (bool, string) {
		left := processesNamed(s.t, goSingExe)
		if len(left) == 0 {
			return true, ""
		}
		return false, fmt.Sprintf("%d still run, e.g. pid %d (elevated=%v)", len(left), left[0].PID, left[0].Elevated)
	})
}

func testQuit(t *testing.T, fromTray bool) {
	modes(t, func(t *testing.T, elevated bool) {
		t.Run("while stopped", func(t *testing.T) {
			s := newScenario(t, elevated)
			app := s.installed(fakeConfig("quit", nil))

			app.quit(fromTray)
			if code := app.waitExit(20 * time.Second); code != 0 {
				t.Errorf("go-sing exited with code %d, want 0", code)
			}
			s.assertNoGoSingLeft()

			again := s.launch()
			again.waitWindow(true, 30*time.Second)
			again.waitForStart("Start", true)
		})

		t.Run("while the VPN runs", func(t *testing.T) {
			s := newScenario(t, elevated)
			app := s.installed(fakeConfig("quit", nil))
			app.mustPress("start")
			s.waitSingBoxRunning()
			app.waitRunning()

			app.quit(fromTray)
			if code := app.waitExit(30 * time.Second); code != 0 {
				t.Errorf("go-sing exited with code %d, want 0", code)
			}
			s.waitNoSingBox("quitting go-sing should stop the VPN")
			s.assertNoGoSingLeft()
		})
	})
}

func TestQuitButton(t *testing.T)      { testQuit(t, false) }
func TestQuitFromTheTray(t *testing.T) { testQuit(t, true) }

// TestQuitFromTheTrayWithTheWindowHidden is how go-sing is usually ended: its
// window was closed long ago and only the tray icon is left.
func TestQuitFromTheTrayWithTheWindowHidden(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("quit-hidden", nil))
		window := app.waitWindow(true, 20*time.Second)
		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()
		if err := admin.CloseWindow(window.Handle); err != nil {
			t.Fatal(err)
		}
		app.waitWindow(false, 10*time.Second)

		app.quit(true)
		if code := app.waitExit(30 * time.Second); code != 0 {
			t.Errorf("go-sing exited with code %d, want 0", code)
		}
		s.waitNoSingBox("quitting go-sing should stop the VPN")
		s.assertNoGoSingLeft()
	})
}

func TestQuitRightAfterStart(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("hasty", nil))

		app.mustPress("start")
		app.quit(false)
		app.waitExit(30 * time.Second)
		time.Sleep(scaled(3 * time.Second))
		s.waitNoSingBox("quitting right after Start should leave no sing-box behind")
	})
}

// TestOpeningAgainRightAfterQuit is how go-sing is restarted by hand: Quit, and a
// double click as soon as the window is gone.
func TestOpeningAgainRightAfterQuit(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("reopen", nil))
		app.waitWindow(true, 20*time.Second)
		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()

		app.quit(false)
		s.eventually("go-sing's window should go away", 30*time.Second, func() (bool, string) {
			_, shown := app.window()
			return !shown, "the window is still there"
		})
		again := s.launch()
		s.eventually("the go-sing that was opened next should show a window", 30*time.Second, func() (bool, string) {
			if !again.running() {
				return false, "it is gone: " + again.exitReason()
			}
			window, ok := again.window()
			return ok && window.Visible, "it has no window yet"
		})
		if code := app.waitExit(20 * time.Second); code != 0 {
			t.Errorf("the go-sing that was quit exited with code %d, want 0", code)
		}

		again.waitForStart("Start", true)
		again.mustPress("start")
		s.waitSingBoxRunning()
		again.waitRunning()
	})
}

func TestKilledGoSingLeavesNoVPNBehind(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("killed", nil))
		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()

		// What Task Manager's "End task" does, and in effect what a crash does.
		app.kill()
		s.waitNoSingBox("a VPN that nothing shows and nothing can stop should not stay up after go-sing dies")
	})
}

// TestTaskkillWithoutForce is about a close request that "taskkill" sends without
// /F: it reaches the main window only, so it must do what the close button does.
func TestTaskkillWithoutForce(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("taskkill", nil))
	app.waitWindow(true, 20*time.Second)
	app.mustPress("start")
	record := s.waitLaunches(1)[0]
	app.waitRunning()

	if output, err := admin.Run("taskkill.exe", "/PID", strconv.Itoa(int(app.PID))); err != nil {
		t.Fatalf("taskkill: %v: %s", err, output)
	}
	app.waitWindow(false, 10*time.Second)
	s.throughout("go-sing and the VPN should carry on behind the hidden window", 4*time.Second, func() (bool, string) {
		if !app.running() {
			return false, "go-sing exited"
		}
		return len(s.singBoxes()) == 1, fmt.Sprintf("%d sing-box processes run", len(s.singBoxes()))
	})
	if !app.choose("Show") {
		t.Fatal("the tray menu's Show is greyed out")
	}
	app.waitWindow(true, 10*time.Second)

	app.quit(true)
	if code := app.waitExit(40 * time.Second); code != 0 {
		t.Errorf("go-sing exited with code %d, want 0", code)
	}
	s.waitNoSingBox("Quit should end sing-box")
	if reason := s.exitReason(record.PID); reason != "interrupt" {
		t.Errorf("sing-box was ended without being asked to shut down (the reason it left: %q)", reason)
	}
}

// TestHiddenWindowsAskedToClose is about tools that end a program by asking each of
// its windows to close: go-sing has two hidden ones for its tray icon, and the
// toolkit ends the program when either of them goes.
func TestHiddenWindowsAskedToClose(t *testing.T) {
	for _, which := range []struct {
		name  string
		match func(Window) bool
	}{
		{"the tray icon's window", func(window Window) bool { return window.Class == "SystrayClass" }},
		{"the toolkit's hidden window", func(window Window) bool { return window.Title == "SystrayMonitor" }},
		{"every window", func(Window) bool { return true }},
	} {
		t.Run(which.name, func(t *testing.T) {
			s := newScenario(t, false)
			app := s.installed(fakeConfig("asked-to-close", nil))
			app.waitWindow(true, 20*time.Second)
			app.mustPress("start")
			record := s.waitLaunches(1)[0]
			app.waitRunning()

			all, err := admin.Windows()
			if err != nil {
				t.Fatal(err)
			}
			asked := 0
			for _, window := range all {
				if window.PID != app.PID || !which.match(window) {
					continue
				}
				if err := admin.CloseWindow(window.Handle); err != nil {
					t.Fatal(err)
				}
				asked++
			}
			if asked == 0 {
				t.Fatal("go-sing has no such window")
			}

			if code := app.waitExit(40 * time.Second); code != 0 {
				t.Errorf("go-sing exited with code %d, want 0", code)
			}
			s.waitNoSingBox("a go-sing that ends should take the VPN down with it")
			if reason := s.exitReason(record.PID); reason != "interrupt" {
				t.Errorf("sing-box was ended without being asked to shut down (the reason it left: %q)", reason)
			}
			s.assertNoGoSingLeft()
		})
	}
}

func TestRelaunchAfterBeingKilledRegainsControl(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("relaunch", nil))
		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()
		app.kill()

		again := s.launch()
		state := again.waitForState("the new go-sing should offer either Start or Stop", 60*time.Second, func(state State) (bool, string) {
			start, stop := state.Button("start"), state.Button("stop")
			return start.Text == "Start" && start.Enabled != stop.Enabled,
				fmt.Sprintf("Start reads %q enabled=%v, Stop enabled=%v", start.Text, start.Enabled, stop.Enabled)
		})
		if state.Button("stop").Enabled {
			again.mustPress("stop")
			s.waitNoSingBox("Stop should end the sing-box the previous go-sing left")
			again.waitStopped()
		}

		again.mustPress("start")
		again.waitRunning()
		s.throughout("exactly one sing-box should run after the restart", 5*time.Second, func() (bool, string) {
			return len(s.singBoxes()) == 1, fmt.Sprintf("%d sing-box processes run", len(s.singBoxes()))
		})
		again.mustPress("stop")
		s.waitNoSingBox("Stop should end sing-box")
		again.waitStopped()
	})
}

func TestQuitWhileSingBoxIsDownloading(t *testing.T) {
	s := newScenario(t, false)
	delivery := s.release("2.0.0-e2e", fakebox)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s.content.Handle(s.archivePath("2.0.0-e2e"), serveHang(release))
	s.content.ServeJSON("/delivery", delivery)
	s.serveSubscription("default", fakeConfig("downloading", nil))

	app := s.launch()
	app.waitForStart("Downloading...", false)
	s.eventually("the download should have begun", 20*time.Second, func() (bool, string) {
		return s.content.Hits(s.archivePath("2.0.0-e2e")) > 0, "the archive was not requested"
	})

	app.quit(false)
	if code := app.waitExit(20 * time.Second); code != 0 {
		t.Errorf("go-sing exited with code %d, want 0", code)
	}
	if _, err := os.Stat(filepath.Join(s.dataDir, singBoxExe)); err == nil {
		t.Errorf("a sing-box.exe exists although its download never finished")
	}
}

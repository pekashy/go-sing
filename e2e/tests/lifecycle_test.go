//go:build windows

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests in this file use the stand-in sing-box; those with the real one and real traffic are in tunnel_test.go.

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func (s *scenario) waitLaunches(count int) []launchRecord {
	s.t.Helper()
	var records []launchRecord
	s.eventually(fmt.Sprintf("sing-box should have been started %d time(s)", count), 20*time.Second, func() (bool, string) {
		records = s.launches()
		return len(records) >= count, fmt.Sprintf("it was started %d time(s)", len(records))
	})
	return records
}

func assertNoErrorsLogged(t *testing.T, logs string) {
	t.Helper()
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(strings.ToLower(line), "error") {
			t.Errorf("the log window shows an error although nothing went wrong: %s", strings.TrimSpace(line))
		}
	}
}

func assertTray(t *testing.T, state State, startEnabled, stopEnabled bool) {
	t.Helper()
	start, stop := state.TrayItem("Start VPN"), state.TrayItem("Stop VPN")
	if start.Enabled != startEnabled || stop.Enabled != stopEnabled {
		t.Errorf("tray menu: %q enabled=%v, %q enabled=%v; want %v and %v",
			start.Label, start.Enabled, stop.Label, stop.Enabled, startEnabled, stopEnabled)
	}
}

func TestStartAndStop(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("start-stop", nil))
		assertTray(t, app.waitStopped(), true, false)

		app.mustPress("start")
		process := s.waitSingBoxRunning()
		assertTray(t, app.waitRunning(), false, true)
		if !process.Elevated {
			t.Errorf("sing-box runs without administrator rights, so it could not create its network device")
		}
		record := s.waitLaunches(1)[0]
		if !samePath(record.ConfigPath, filepath.Join(s.dataDir, "config.json")) {
			t.Errorf("sing-box was given the config %q, want the one in %s", record.ConfigPath, s.dataDir)
		}
		if !samePath(record.WorkingDir, s.dir) {
			t.Errorf("sing-box runs in %q, want go-sing's folder %q", record.WorkingDir, s.dir)
		}
		app.waitForLog("VPN connection established", 15*time.Second)

		app.mustPress("stop")
		s.waitNoSingBox("Stop should end sing-box")
		assertTray(t, app.waitStopped(), true, false)
		assertNoErrorsLogged(t, app.waitForLog("VPN connection stopped", 15*time.Second).Logs)
	})
}

// exitReason is what the stand-in sing-box wrote down when it ended by its own
// doing; one that was killed leaves nothing.
func (s *scenario) exitReason(pid int) string {
	reason, _ := os.ReadFile(filepath.Join(s.singBoxDir(), "fakebox", strconv.Itoa(pid)+".exit"))
	return string(reason)
}

// A sing-box that is killed has no chance to take its network device, routes and DNS settings away.
func TestSingBoxIsAskedToShutDown(t *testing.T) {
	ways := []struct {
		name string
		end  func(app *App)
	}{
		{"by Stop", func(app *App) { app.mustPress("stop") }},
		{"by Quit", func(app *App) { app.quit(false) }},
		{"when go-sing is killed", func(app *App) { app.kill() }},
	}
	modes(t, func(t *testing.T, elevated bool) {
		for _, way := range ways {
			t.Run(way.name, func(t *testing.T) {
				s := newScenario(t, elevated)
				app := s.installed(fakeConfig("orderly", nil))
				app.mustPress("start")
				record := s.waitLaunches(1)[0]
				app.waitRunning()

				way.end(app)
				s.waitNoSingBox("sing-box should end")
				if reason := s.exitReason(record.PID); reason != "interrupt" {
					t.Errorf("sing-box was ended without being asked to shut down (the reason it left: %q)", reason)
				}
				if log := s.readData(filepath.Join("logs", "sing-box.log")); strings.Contains(log, "was ended") {
					t.Errorf("sing-box's log file says that it was ended by force:\n%s", indent(lastLines(log, 5)))
				}
				s.eventually("sing-box's last words should be in its log file", 5*time.Second, func() (bool, string) {
					log := s.readData(filepath.Join("logs", "sing-box.log"))
					return strings.Contains(log, "sing-box closed"), "it ends with:\n" + indent(lastLines(log, 5))
				})
			})
		}
	})
}

// TestSingBoxThatWillNotGoIsEnded covers a sing-box that hangs: asking is not enough then.
func TestSingBoxThatWillNotGoIsEnded(t *testing.T) {
	stubborn := fakeConfig("stubborn", map[string]any{"ignore_interrupt": true})
	modes(t, func(t *testing.T, elevated bool) {
		t.Run("by Stop", func(t *testing.T) {
			s := newScenario(t, elevated)
			app := s.installed(stubborn)
			app.mustPress("start")
			s.waitSingBoxRunning()
			app.waitRunning()

			app.mustPress("stop")
			s.waitNoSingBox("Stop should end a sing-box that does not shut down when asked")
			app.waitStopped()
			assertNoErrorsLogged(t, app.waitForLog("VPN connection stopped", 15*time.Second).Logs)
			app.waitForLog("did not shut down", 5*time.Second)

			app.mustPress("start")
			s.waitLaunches(2)
			app.waitRunning()
		})

		t.Run("by Quit", func(t *testing.T) {
			s := newScenario(t, elevated)
			app := s.installed(stubborn)
			app.mustPress("start")
			s.waitSingBoxRunning()
			app.waitRunning()

			app.quit(false)
			if code := app.waitExit(30 * time.Second); code != 0 {
				t.Errorf("go-sing exited with code %d, want 0", code)
			}
			s.waitNoSingBox("quitting go-sing should end a sing-box that does not shut down when asked")
			s.assertNoGoSingLeft()
		})
	})
}

// TestEndingTheSupervisorEndsTheVPN is about the second go-sing.exe that Task
// Manager shows while the VPN is up, which is the process that runs sing-box.
func TestEndingTheSupervisorEndsTheVPN(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("supervisor-ended", nil))
		window := app.waitWindow(true, 20*time.Second)
		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()
		// Most users close the window while the VPN runs, and go-sing carries on in the notification area.
		if err := admin.CloseWindow(window.Handle); err != nil {
			t.Fatal(err)
		}
		app.waitWindow(false, 10*time.Second)

		var supervisors []Process
		for _, process := range processesNamed(t, goSingExe) {
			if process.PID != app.PID {
				supervisors = append(supervisors, process)
			}
		}
		if len(supervisors) != 1 {
			t.Fatalf("%d go-sing processes run beside the one with the window, want the one that runs sing-box", len(supervisors))
		}
		if err := admin.Kill(supervisors[0].PID); err != nil {
			t.Fatal(err)
		}

		s.waitNoSingBox("sing-box should not outlive the process that runs it")
		// go-sing has no kill switch: traffic goes past the VPN now, which the user must not miss.
		app.waitWindow(true, 10*time.Second)
		app.waitStopped()
		app.waitForLog("VPN connection lost", 10*time.Second)
		app.waitForLog("outside the VPN", 10*time.Second)

		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()
	})
}

func TestStartAndStopFromTheTray(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("tray", nil))

		if !app.choose("Start VPN") {
			t.Fatal("the tray menu's Start VPN is greyed out although the VPN can be started")
		}
		s.waitSingBoxRunning()
		app.waitRunning()

		if !app.choose("Stop VPN") {
			t.Fatal("the tray menu's Stop VPN is greyed out although the VPN runs")
		}
		s.waitNoSingBox("the tray menu's Stop VPN should end sing-box")
		app.waitStopped()
	})
}

func consoleWindows(t *testing.T) map[uintptr]Window {
	t.Helper()
	windows, err := admin.Windows()
	if err != nil {
		t.Fatal(err)
	}
	consoles := map[uintptr]Window{}
	for _, window := range windows {
		switch window.Class {
		case "ConsoleWindowClass", "CASCADIA_HOSTING_WINDOW_CLASS":
			if window.Visible {
				consoles[window.Handle] = window
			}
		}
	}
	return consoles
}

func TestStartingOpensNoConsoleWindow(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("console", nil))
		before := consoleWindows(t)

		app.mustPress("start")
		record := s.waitLaunches(1)[0]
		app.waitRunning()
		time.Sleep(scaled(2 * time.Second))

		if record.ConsoleVisible {
			t.Errorf("sing-box was started with a visible console window")
		}
		for handle, window := range consoleWindows(t) {
			if _, old := before[handle]; !old {
				t.Errorf("starting the VPN put a console window on the screen (title %q)", window.Title)
			}
		}
		s.pictureAlways()
	})
}

func TestPressingStartTwiceStartsOneSingBox(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("double-start", nil))

		app.mustPress("start")
		app.press("start")
		app.waitRunning()
		time.Sleep(scaled(3 * time.Second))

		if count := len(s.launches()); count != 1 {
			t.Errorf("sing-box was started %d times, want once", count)
		}
		if count := len(s.singBoxes()); count != 1 {
			t.Errorf("%d sing-box processes run, want one", count)
		}
	})
}

func TestFailedStartIsReported(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		reason := "start service: boom-" + randomToken()
		var chatter []string
		for i := 1; i <= 8; i++ {
			chatter = append(chatter, fmt.Sprintf("INFO[0000] preparing step %d", i))
		}
		app := s.installed(fakeConfig("failing", map[string]any{
			"silent_start":  true,
			"stderr":        chatter,
			"exit_after_ms": 300,
			"exit_code":     1,
			"final_stderr":  []string{"FATAL[0000] " + reason},
		}))

		app.mustPress("start")
		s.waitLaunches(1)
		s.waitNoSingBox("the failing sing-box should have ended by itself")

		app.waitStopped()
		app.waitForLog(reason, 20*time.Second)
		app.assertNoConnectionClaimed("sing-box failed to start")
	})
}

// TestStopWhileSingBoxIsStillStarting presses Stop before sing-box has said that
// it is up, as a user does whose connection hangs.
func TestStopWhileSingBoxIsStillStarting(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("slow-start", map[string]any{
			"start_delay_ms": scaled(30 * time.Second).Milliseconds(),
		}))

		app.mustPress("start")
		record := s.waitLaunches(1)[0]
		s.waitSingBoxRunning()
		s.eventually("Stop should be usable while sing-box is still starting", 10*time.Second, func() (bool, string) {
			return app.press("stop"), "it stays disabled"
		})
		s.waitNoSingBox("Stop should end a sing-box that has not finished starting")
		app.waitStopped()
		app.assertNoConnectionClaimed("sing-box never finished starting")
		// A sing-box that is still starting is asked to shut down too, and the stand-in answers as sing-box does.
		if reason := s.exitReason(record.PID); reason != "interrupt" {
			t.Errorf("sing-box was ended without being asked to shut down (the reason it left: %q)", reason)
		}
		if log := s.readData(filepath.Join("logs", "sing-box.log")); strings.Contains(log, "was ended") {
			t.Errorf("sing-box's log file says that it was ended by force:\n%s", indent(lastLines(log, 5)))
		}
	})
}

func TestCrashOfSingBoxIsNoticed(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("crash", nil))

		app.mustPress("start")
		process := s.waitSingBoxRunning()
		app.waitRunning()

		if err := admin.Kill(process.PID); err != nil {
			t.Fatal(err)
		}
		app.waitStopped()

		app.mustPress("start")
		s.waitLaunches(2)
		app.waitRunning()
	})
}

// startForeignSingBox runs another sing-box.exe that has nothing to do with this
// go-sing, as a second VPN client on the same PC would.
func (s *scenario) startForeignSingBox() uint32 {
	s.t.Helper()
	dir := filepath.Join(s.home, "another client")
	if err := os.MkdirAll(dir, 0755); err != nil {
		s.t.Fatal(err)
	}
	exe, config := filepath.Join(dir, singBoxExe), filepath.Join(dir, "config.json")
	if err := os.WriteFile(exe, fakebox, 0755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(fakeConfig("foreign", nil)), 0644); err != nil {
		s.t.Fatal(err)
	}
	pid, err := admin.Spawn(SpawnRequest{Exe: exe, Args: []string{"run", "-c", config, "-D", dir}, Dir: dir, NoWindow: true})
	if err != nil {
		s.t.Fatal(err)
	}
	s.eventually("the other sing-box should be running", 10*time.Second, func() (bool, string) {
		return len(processesAt(s.t, exe)) == 1, "it is not"
	})
	return pid
}

func TestStopLeavesOtherSingBoxesAlone(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("neighbour", nil))
		foreign := s.startForeignSingBox()

		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()
		app.mustPress("stop")
		s.waitNoSingBox("Stop should end go-sing's own sing-box")
		app.waitStopped()
		time.Sleep(scaled(2 * time.Second))

		if !processExists(foreign) {
			t.Errorf("stopping the VPN also killed a sing-box that go-sing had not started")
		}
	})
}

func TestAnotherSingBoxIsNotTakenForOurs(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("mistaken", nil))
		s.startForeignSingBox()

		app.mustPress("start")
		process := s.waitSingBoxRunning()
		app.waitRunning()
		if err := admin.Kill(process.PID); err != nil {
			t.Fatal(err)
		}
		// go-sing's own sing-box is gone; the other one must not keep the window on "running".
		app.waitStopped()
	})
}

func TestRestartingQuickly(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("restarts", nil))

		pressWhenPossible := func(button string) {
			t.Helper()
			s.eventually(fmt.Sprintf("the %s button should become usable", button), 15*time.Second, func() (bool, string) {
				return app.press(button), "it stays disabled"
			})
		}
		const rounds = 4
		for round := 1; round <= rounds; round++ {
			pressWhenPossible("start")
			s.waitLaunches(round)
			s.waitSingBoxRunning()
			pressWhenPossible("stop")
			s.waitNoSingBox(fmt.Sprintf("round %d: Stop should end sing-box", round))
		}

		pressWhenPossible("start")
		s.waitLaunches(rounds + 1)
		app.waitRunning()
		s.throughout("sing-box should keep running after the last start", 5*time.Second, func() (bool, string) {
			return len(s.singBoxes()) == 1, fmt.Sprintf("%d sing-box processes run", len(s.singBoxes()))
		})
		if ok, detail := app.responsive(); !ok {
			t.Errorf("after %d restarts: %s", rounds, detail)
		}
	})
}

func TestSingBoxOutputIsShown(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		line := "hello-from-sing-box-" + randomToken()
		app := s.installed(fakeConfig("output", map[string]any{"stderr": []string{"INFO[0000] " + line}}))

		app.mustPress("start")
		app.waitForLog(line, 20*time.Second)
	})
}

func (s *scenario) floodProgress() string {
	files, _ := filepath.Glob(filepath.Join(s.dataDir, "fakebox", "*.flood"))
	if len(files) == 0 {
		return "nothing written yet"
	}
	data, _ := os.ReadFile(files[0])
	return string(data)
}

func TestBusySingBoxLogStallsNothing(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		const lines = 20000
		app := s.installed(fakeConfig("flood", map[string]any{"flood_lines": lines, "flood_per_sec": 4000}))

		app.mustPress("start")
		s.waitSingBoxRunning()

		// A stand-in that nobody reads fast enough blocks on its lines, and a real sing-box that blocks carries no traffic.
		s.eventually(fmt.Sprintf("sing-box should get its %d log lines written", lines), 40*time.Second, func() (bool, string) {
			if ok, detail := app.responsive(); !ok {
				t.Fatalf("while sing-box was logging heavily: %s", detail)
			}
			progress := s.floodProgress()
			return strings.HasSuffix(progress, "done"), "lines written so far: " + progress
		})

		app.waitRunning()
		app.mustPress("stop")
		s.waitNoSingBox("Stop should end sing-box after the busy period")
		app.waitStopped()
		if ok, detail := app.responsive(); !ok {
			t.Errorf("after the busy period: %s", detail)
		}

		app.quit(false)
		if code := app.waitExit(20 * time.Second); code != 0 {
			t.Errorf("go-sing exited with code %d, want 0", code)
		}
	})
}

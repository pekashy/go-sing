//go:build windows

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestWindowIsOnlyTouchedFromItsOwnThread(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("threads", map[string]any{"stderr": []string{"INFO[0000] one", "INFO[0000] two"}}))

		app.mustPress("start")
		s.waitSingBoxRunning()
		app.waitRunning()
		app.mustPress("Update Config")
		app.waitForLog("Configuration updated successfully", 20*time.Second)
		app.mustPress("stop")
		s.waitNoSingBox("Stop should end sing-box")
		app.waitStopped()
		app.quit(false)
		app.waitExit(20 * time.Second)

		// The toolkit that draws the window reports every call made from a wrong thread;
		// such calls race with the drawing and are what random freezes and crashes are made of.
		stderr := app.Stderr()
		if reports := strings.Count(stderr, threadReport); reports > 0 {
			first := stderr[strings.Index(stderr, threadReport):]
			t.Errorf("go-sing changed its window from a wrong thread %d times in one short session; the first report:\n%s",
				reports, indent(lastLines(firstLines(first, 2), 2)))
		}
	})
}

// TestMouseClicksReachTheButtons presses Start and Stop with the mouse. The other
// tests press buttons through go-sing's test hook; this one shows that the hook
// stands for something a user can really do.
func TestMouseClicksReachTheButtons(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		app := s.installed(fakeConfig("mouse", nil))
		window := app.waitWindow(true, 20*time.Second)

		click := func(name string) {
			t.Helper()
			state, err := app.State()
			if err != nil {
				t.Fatal(err)
			}
			button := state.Button(name)
			if !button.Enabled || button.Width == 0 {
				t.Fatalf("the %s button cannot be clicked: %+v", name, button)
			}
			origin, err := admin.ClientOrigin(window.Handle)
			if err != nil {
				t.Fatal(err)
			}
			x := origin.X + int32(button.X+button.Width/2)
			y := origin.Y + int32(button.Y+button.Height/2)
			if err := admin.Click(window.Handle, x, y); err != nil {
				t.Fatal(err)
			}
		}

		click("start")
		s.waitSingBoxRunning()
		app.waitRunning()
		host.screenshot(s.name)
		click("stop")
		s.waitNoSingBox("a mouse click on Stop should end sing-box")
		app.waitStopped()
	})
}

func TestTrayIconIsShown(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("tray-icon", nil))
	app.waitWindow(true, 20*time.Second)
	time.Sleep(scaled(2 * time.Second))

	// The toolkit says so when it is handed an icon it cannot put in the notification area.
	for _, line := range strings.Split(app.Stderr(), "\n") {
		if strings.Contains(line, "systray icon") {
			t.Errorf("go-sing has no usable icon for the notification area: %s", strings.TrimSpace(line))
		}
	}
}

// trayIconShown tells whether the notification area holds an icon of the window,
// and skips the test where a program cannot read the notification area.
func trayIconShown(t *testing.T, owner uintptr) bool {
	t.Helper()
	owners, readable, err := trayIconOwners()
	if err != nil {
		t.Fatal(err)
	}
	if !readable {
		t.Skip("this Windows does not let a program read what its notification area holds")
	}
	for _, each := range owners {
		if each == owner {
			return true
		}
	}
	return false
}

// TestQuitTakesTheTrayIconAway is about the icon of a go-sing that is gone: Windows
// keeps showing it until the mouse passes over it, unless go-sing removed it.
func TestQuitTakesTheTrayIconAway(t *testing.T) {
	for _, way := range []struct {
		name             string
		hidden, fromTray bool
	}{
		{"the Quit button", false, false},
		{"the tray menu, with the window hidden", true, true},
	} {
		t.Run(way.name, func(t *testing.T) {
			s := newScenario(t, false)
			app := s.installed(fakeConfig("tray-icon", nil))
			window := app.waitWindow(true, 20*time.Second)

			var owner uintptr
			s.eventually("go-sing's icon should be in the notification area", 20*time.Second, func() (bool, string) {
				all, err := user.Windows()
				if err != nil {
					return false, err.Error()
				}
				for _, each := range all {
					if each.PID == app.PID && each.Class == "SystrayClass" {
						owner = each.Handle
						return trayIconShown(t, owner), "the notification area has no icon of go-sing's"
					}
				}
				return false, "go-sing has no window for its icon"
			})

			if way.hidden {
				if err := admin.CloseWindow(window.Handle); err != nil {
					t.Fatal(err)
				}
				app.waitWindow(false, 10*time.Second)
			}
			app.quit(way.fromTray)
			app.waitExit(30 * time.Second)
			if detail, gone := s.wait(5*time.Second, func() (bool, string) {
				return !trayIconShown(t, owner), "go-sing's icon is still in the notification area"
			}); !gone {
				t.Error(detail)
			}
		})
	}
}

// TestStartupWithAFastSubscriptionServer starts go-sing several times against a
// subscription server that answers at once, as one on the same network does. The
// answer then arrives while the window is still being put together.
func TestStartupWithAFastSubscriptionServer(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		for attempt := 1; attempt <= 5; attempt++ {
			s := newScenario(t, elevated)
			s.content.SetLatency(0)
			app := s.installed(fakeConfig("fast-server", nil))
			s.throughout(fmt.Sprintf("launch %d: go-sing should stay up", attempt), 4*time.Second, func() (bool, string) {
				if !app.running() {
					return false, app.exitReason()
				}
				return true, ""
			})
			app.quit(false)
			app.waitExit(20 * time.Second)
		}
	})
}

//go:build windows

package e2e

import (
	"fmt"
	"net/url"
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

// The other tests press buttons through go-sing's test hook; this one shows that the hook stands for something a user can really do.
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
		s.pictureAlways()
		click("stop")
		s.waitNoSingBox("a mouse click on Stop should end sing-box")
		app.waitStopped()
	})
}

func TestTrayIconIsShown(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("tray-icon", nil))
	app.waitWindow(true, 20*time.Second)
	owner := app.trayWindow()
	s.eventually("Windows should have an icon of go-sing's for its notification area", 20*time.Second, func() (bool, string) {
		return trayIconKnown(owner), "it knows none"
	})
	time.Sleep(scaled(2 * time.Second))
	s.pictureTray(app, false)

	// The toolkit says so when it is handed an icon it cannot put in the notification area.
	for _, line := range strings.Split(app.Stderr(), "\n") {
		if strings.Contains(line, "systray icon") {
			t.Errorf("go-sing has no usable icon for the notification area: %s", strings.TrimSpace(line))
		}
	}
}

// pictureTray shows what the tests otherwise read through go-sing's test hook: the icon among the notification area's hidden ones, and its menu.
func (s *scenario) pictureTray(app *App, menu bool) {
	s.t.Helper()
	if !*flagRecord {
		return
	}
	window := app.waitWindow(true, 20*time.Second)
	// Windows key and B puts the keyboard on the arrow that opens the hidden icons, where the newest one comes first.
	keys := []string{"meta_l-b", "ret"}
	if menu {
		keys = append(keys, "shift-f10")
	}
	for _, key := range keys {
		host.pressKey(key)
		time.Sleep(scaled(1500 * time.Millisecond))
	}
	s.picture()
	if menu {
		host.pressKey("esc")
	}
	// A click elsewhere closes the hidden icons whatever the keyboard is on by now.
	if origin, err := user.ClientOrigin(window.Handle); err == nil {
		user.Click(window.Handle, origin.X+200, origin.Y-12)
	}
	time.Sleep(scaled(time.Second))
}

// withRegionalFormat changes the user's regional format, from which the toolkit
// takes its language, for the length of a test.
func (s *scenario) withRegionalFormat(name string) {
	s.t.Helper()
	set := func(name string) (string, error) {
		return user.Run("powershell.exe", "-NoProfile", "-Command", "$before = (Get-Culture).Name; Set-Culture "+name+"; $before")
	}
	before, err := set(name)
	if err != nil || before == "" {
		s.t.Fatalf("set the regional format: %v: %s", err, before)
	}
	s.t.Cleanup(func() {
		if output, err := set(before); err != nil {
			s.t.Errorf("put the regional format %q back: %v: %s", before, err, output)
		}
	})
}

// TestTrayMenuWhereWindowsIsNotSetToEnglish is about the toolkit's own quit item:
// it adds one to a menu that ends with no item it knows for one, and under a
// Russian regional format it looks for the Russian word.
func TestTrayMenuWhereWindowsIsNotSetToEnglish(t *testing.T) {
	s := newScenario(t, false)
	s.withRegionalFormat("ru-RU")
	app := s.installed(fakeConfig("regional-format", nil))
	// Fyne's own entry reaches the screen only in the menu that go-sing sets first, which the original program replaced at the first start.
	s.pictureTray(app, true)
	app.mustPress("start")
	record := s.waitLaunches(1)[0]
	state := app.waitRunning()

	var labels []string
	for _, item := range state.Tray {
		labels = append(labels, item.Label)
	}
	if got, want := strings.Join(labels, " | "), "Show | Start VPN (Connected) | Stop VPN | Quit"; got != want {
		t.Errorf("the tray menu reads %q, want %q", got, want)
	}

	// The last item is the one that ends go-sing, whoever put it there.
	app.post("/tray", url.Values{"label": {labels[len(labels)-1]}}, "")
	if code := app.waitExit(40 * time.Second); code != 0 {
		t.Errorf("go-sing exited with code %d, want 0", code)
	}
	s.waitNoSingBox("quitting from the tray menu should take the VPN down")
	if reason := s.exitReason(record.PID); reason != "interrupt" {
		t.Errorf("sing-box was ended without being asked to shut down (the reason it left: %q)", reason)
	}
}

func (a *App) trayWindow() uintptr {
	a.s.t.Helper()
	var owner uintptr
	a.s.eventually("go-sing should have a window for its icon", 20*time.Second, func() (bool, string) {
		all, err := user.Windows()
		if err != nil {
			return false, err.Error()
		}
		for _, each := range all {
			if each.PID == a.PID && each.Class == "SystrayClass" {
				owner = each.Handle
				return true, ""
			}
		}
		return false, "it has none"
	})
	return owner
}

// trayIconShown tells whether the notification area holds an icon of the window,
// and skips the test where a program cannot read the notification area.
func trayIconShown(t *testing.T, owner uintptr) (bool, string) {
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
			return true, "go-sing's icon is still in the notification area"
		}
	}
	known := "and Windows knows none of that window"
	if trayIconKnown(owner) {
		known = "although Windows knows one of that window"
	}
	return false, fmt.Sprintf("none of the %d icons in the notification area's toolbars is go-sing's, %s", len(owners), known)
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

			owner := app.trayWindow()
			s.eventually("go-sing's icon should be in the notification area", 20*time.Second, func() (bool, string) {
				return trayIconShown(t, owner)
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
				shown, where := trayIconShown(t, owner)
				return !shown, where
			}); !gone {
				t.Error(detail)
			}
		})
	}
}

// A subscription server on the same network answers while the window is still being put together.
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
			s.picture()
			app.quit(false)
			app.waitExit(20 * time.Second)
		}
	})
}

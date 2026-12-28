//go:build windows

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The tests in this file switch Windows' elevation prompt back on, which is how
// users' PCs are set up, and answer it with key presses sent from outside the VM.

func promptShown(t *testing.T) bool {
	return len(processesNamed(t, "consent.exe")) > 0
}

func (s *scenario) withElevationPrompt() {
	s.t.Helper()
	if !host.available() {
		s.t.Skip("only a key press from outside the machine can answer the elevation prompt; run with -e2e.host")
	}
	if err := admin.SetConsentPrompt(true); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		for attempt := 0; attempt < 5 && promptShown(s.t); attempt++ {
			host.pressKey("esc")
			time.Sleep(scaled(2 * time.Second))
		}
		admin.SetConsentPrompt(false)
	})
}

func (s *scenario) answerPrompt(key string) {
	s.t.Helper()
	s.eventually("Windows should ask whether to elevate", 20*time.Second, func() (bool, string) {
		return promptShown(s.t), "no prompt appeared"
	})
	time.Sleep(scaled(1500 * time.Millisecond))
	host.screenshot(s.name + "__prompt")
	s.eventually("the prompt should close when answered", 20*time.Second, func() (bool, string) {
		if err := host.pressKey(key); err != nil {
			s.t.Fatal(err)
		}
		time.Sleep(scaled(1500 * time.Millisecond))
		return !promptShown(s.t), "it is still there"
	})
}

func TestElevationPromptAccepted(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("uac-yes", nil))
	s.withElevationPrompt()

	app.mustPress("start")
	s.answerPrompt("alt-y")
	process := s.waitSingBoxRunning()
	app.waitRunning()
	if !process.Elevated {
		t.Errorf("sing-box runs without administrator rights")
	}

	app.mustPress("stop")
	_, asked := s.wait(6*time.Second, func() (bool, string) { return promptShown(t), "" })
	if asked && *flagRecord {
		// The prompt is on the screen a moment after its process is there.
		time.Sleep(scaled(1500 * time.Millisecond))
	}
	s.picture()
	if asked {
		host.screenshot(s.name + "__second-prompt")
		t.Errorf("stopping the VPN made Windows ask for elevation a second time")
		s.answerPrompt("alt-y")
	}
	s.waitNoSingBox("Stop should end sing-box")
	app.waitStopped()
}

// TestQuitWhileThePromptIsOpen answers the prompt only after go-sing was told to
// quit: a sing-box that started then would run with nothing to stop it.
func TestQuitWhileThePromptIsOpen(t *testing.T) {
	for _, answer := range []struct{ name, key string }{
		{"and accepted afterwards", "alt-y"},
		{"and declined afterwards", "esc"},
	} {
		t.Run(answer.name, func(t *testing.T) {
			s := newScenario(t, false)
			app := s.installed(fakeConfig("uac-quit", nil))
			s.withElevationPrompt()

			app.mustPress("start")
			s.eventually("Windows should ask whether to elevate", 20*time.Second, func() (bool, string) {
				return promptShown(t), "no prompt appeared"
			})
			app.quit(false)
			time.Sleep(scaled(2 * time.Second))
			s.answerPrompt(answer.key)

			if code := app.waitExit(40 * time.Second); code != 0 {
				t.Errorf("go-sing exited with code %d, want 0", code)
			}
			s.throughout("no sing-box should run once go-sing was quit", 6*time.Second, func() (bool, string) {
				return len(s.singBoxes()) == 0, "a sing-box process runs"
			})
			s.assertNoGoSingLeft()
		})
	}
}

// TestStopWhileThePromptIsOpen answers the prompt only after Stop was pressed:
// when go-sing is not in front, Windows shows the prompt as a button on the
// taskbar, and the window can be used meanwhile.
func TestStopWhileThePromptIsOpen(t *testing.T) {
	for _, answer := range []struct{ name, key string }{
		{"and accepted afterwards", "alt-y"},
		{"and declined afterwards", "esc"},
	} {
		t.Run(answer.name, func(t *testing.T) {
			s := newScenario(t, false)
			app := s.installed(fakeConfig("uac-stop", nil))
			s.withElevationPrompt()

			app.mustPress("start")
			s.eventually("Windows should ask whether to elevate", 20*time.Second, func() (bool, string) {
				return promptShown(t), "no prompt appeared"
			})
			app.mustPress("stop")
			app.waitStopped()
			s.answerPrompt(answer.key)

			s.throughout("no sing-box should run once Stop was pressed", 6*time.Second, func() (bool, string) {
				return len(s.singBoxes()) == 0, "a sing-box process runs"
			})
			s.eventually("only the go-sing with the window should be left", 15*time.Second, func() (bool, string) {
				left := processesNamed(t, goSingExe)
				return len(left) == 1, fmt.Sprintf("%d go-sing processes run", len(left))
			})
			if state := app.waitStopped(); strings.Contains(strings.ToLower(state.Logs), "error") {
				t.Errorf("a start that the user took back is logged as a failure:\n%s", indent(lastLines(state.Logs, 8)))
			}

			app.mustPress("start")
			s.answerPrompt("alt-y")
			s.waitSingBoxRunning()
			app.waitRunning()
		})
	}
}

func TestElevationPromptDeclined(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("uac-no", nil))
	s.withElevationPrompt()

	app.mustPress("start")
	s.answerPrompt("esc")
	app.waitStopped()
	s.throughout("nothing should run after the prompt was declined", 3*time.Second, func() (bool, string) {
		return len(s.singBoxes()) == 0, "a sing-box process runs"
	})
	app.waitForState("the log window should say that elevation was refused", 15*time.Second, func(state State) (bool, string) {
		logs := strings.ToLower(state.Logs)
		return strings.Contains(logs, "cancel") || strings.Contains(logs, "denied"), "it shows:\n" + indent(lastLines(state.Logs, 8))
	})
	if ok, detail := app.responsive(); !ok {
		t.Error(detail)
	}

	app.mustPress("start")
	s.answerPrompt("alt-y")
	s.waitSingBoxRunning()
	app.waitRunning()
}

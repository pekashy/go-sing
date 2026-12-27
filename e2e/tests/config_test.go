//go:build windows

package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The tests in this file are about the subscription: the URL the user types, the
// config go-sing fetches from it, and what happens when the server misbehaves.

func TestUpdateConfig(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("old-config", nil))
	marker := "new-config-" + randomToken()
	config := fakeConfig(marker, nil)
	subscription := s.serveSubscription("other", config)

	app.typeURL("  " + subscription + "  ")
	app.mustPress("Update Config")
	s.eventually("config.json should hold the new subscription's config", 20*time.Second, func() (bool, string) {
		return s.readData("config.json") == config, "it holds: " + s.readData("config.json")
	})
	app.waitForState("the window should show the new config", 15*time.Second, func(state State) (bool, string) {
		return strings.Contains(state.Config, marker), "it shows: " + state.Config
	})
	s.eventually("the new URL should be saved", 15*time.Second, func() (bool, string) {
		return s.savedAppConfig().SubscriptionURL == subscription, "saved: " + s.readData("app_config.json")
	})

	time.Sleep(scaled(12 * time.Second))
	if version := s.savedAppConfig().CurrentSingBoxVersion; version != installedVersion {
		t.Errorf("saving the URL changed the recorded sing-box version to %q", version)
	}
	if hits := s.content.Hits(s.archivePath(installedVersion)); hits != 0 {
		t.Errorf("updating the config made go-sing download sing-box again (%d times)", hits)
	}

	app.quit(false)
	app.waitExit(20 * time.Second)
	again := s.launch()
	again.waitForState("after a restart the URL field should show the saved subscription", 30*time.Second, func(state State) (bool, string) {
		return state.URL == subscription, fmt.Sprintf("it shows %q", state.URL)
	})
}

func TestBrokenSubscriptionKeepsTheWorkingConfig(t *testing.T) {
	answers := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"server error", serveStatus(http.StatusInternalServerError)},
		{"web page instead of a config", serveBytes([]byte("<html><body>Sign in to this Wi-Fi network</body></html>"), "text/html")},
		{"empty answer", serveBytes(nil, "application/json")},
		{"config cut off in the middle", serveBytes([]byte(`{"log": {"level": "info"}, "inbounds": [`), "application/json")},
	}
	for _, answer := range answers {
		t.Run(answer.name, func(t *testing.T) {
			s := newScenario(t, false)
			good := fakeConfig("good-config", nil)
			app := s.installed(good)
			goodURL := s.savedAppConfig().SubscriptionURL
			s.content.Handle("/sub/broken", answer.handler)

			app.typeURL(s.content.URL + "/sub/broken")
			app.mustPress("Update Config")
			s.eventually("go-sing should have asked the subscription server", 15*time.Second, func() (bool, string) {
				return s.content.Hits("/sub/broken") > 0, "no request arrived"
			})
			time.Sleep(scaled(3 * time.Second))

			if now := s.readData("config.json"); now != good {
				t.Errorf("the working config.json was replaced by the server's answer: %.80q", now)
			}
			if saved := s.savedAppConfig().SubscriptionURL; saved != goodURL {
				t.Errorf("the URL that does not work was saved in place of the one that does")
			}
			app.waitForState("the log window should report the failure", 15*time.Second, func(state State) (bool, string) {
				return strings.Contains(state.Logs, "Error"), "it shows:\n" + indent(lastLines(state.Logs, 8))
			})

			app.mustPress("start")
			s.waitSingBoxRunning()
			app.waitRunning()
		})
	}
}

func TestConfigIsRefreshedInTheBackground(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("refresh-1", nil))

	marker := "refresh-2-" + randomToken()
	second := fakeConfig(marker, nil)
	s.serveSubscription("main", second)
	s.eventually("go-sing should pick up the changed subscription by itself", 100*time.Second, func() (bool, string) {
		return s.readData("config.json") == second, "config.json still holds the old config"
	})
	app.waitForState("the window should show the refreshed config", 15*time.Second, func(state State) (bool, string) {
		return strings.Contains(state.Config, marker), "it shows: " + state.Config
	})

	// Now the subscription page turns into something else, as it does behind a captive portal.
	s.content.Handle("/sub/main", serveBytes([]byte("<html><body>Sign in to this Wi-Fi network</body></html>"), "text/html"))
	before := s.content.Hits("/sub/main")
	s.eventually("go-sing should have asked the subscription server again", 100*time.Second, func() (bool, string) {
		return s.content.Hits("/sub/main") > before, "no request arrived"
	})
	time.Sleep(scaled(3 * time.Second))
	if now := s.readData("config.json"); now != second {
		t.Errorf("the working config.json was replaced by the server's answer: %.80q", now)
	}
}

// TestConfigChangeWhileTheVPNRuns is about a sing-box that reads its config once:
// a new config in the window must not pass for the one that is in use.
func TestConfigChangeWhileTheVPNRuns(t *testing.T) {
	s := newScenario(t, false)
	app := s.installed(fakeConfig("before-the-change", nil))
	const hint = "takes effect at the next start"

	app.mustPress("start")
	running := s.waitSingBoxRunning()
	app.waitRunning()
	app.mustPress("Update Config")
	if state := app.waitForLog("Configuration updated successfully", 15*time.Second); strings.Contains(state.Logs, hint) {
		t.Errorf("the log speaks of a new config although the subscription has not changed:\n%s", indent(lastLines(state.Logs, 6)))
	}

	marker := "after-the-change-" + randomToken()
	changed := fakeConfig(marker, nil)
	s.serveSubscription("main", changed)
	app.mustPress("Update Config")
	s.eventually("config.json should hold the changed config", 20*time.Second, func() (bool, string) {
		return s.readData("config.json") == changed, "it holds: " + s.readData("config.json")
	})
	app.waitForLog(hint, 10*time.Second)
	if now := s.singBoxes(); len(now) != 1 || now[0].PID != running.PID {
		t.Errorf("the change of the config disturbed the sing-box that runs: %v", now)
	}

	app.mustPress("stop")
	s.waitNoSingBox("Stop should end sing-box")
	app.waitStopped()
	app.mustPress("start")
	s.waitLaunches(2)
	app.waitRunning()
}

func TestEmptyURLIsRefused(t *testing.T) {
	s := newScenario(t, false)
	config := fakeConfig("empty-url", nil)
	app := s.installed(config)
	saved := s.readData("app_config.json")

	app.typeURL("   ")
	app.mustPress("Update Config")
	app.waitForLog("Please enter a subscription URL", 15*time.Second)
	if s.readData("config.json") != config || s.readData("app_config.json") != saved {
		t.Errorf("an empty URL changed the saved config or settings")
	}
}

func TestStartIsOfferedOnlyOnceThereIsAConfig(t *testing.T) {
	s := newScenario(t, false)
	s.content.ServeJSON("/delivery", s.release(installedVersion, fakebox))
	s.content.Handle("/sub/main", serveStatus(http.StatusServiceUnavailable))
	s.install(fakebox, installedVersion, s.content.URL+"/sub/main", "")

	app := s.launch()
	state := app.waitForStart("No Config", false)
	if item := state.TrayItem("Start VPN"); item.Enabled || !strings.Contains(item.Label, "No Config") {
		t.Errorf("tray menu item reads %q, enabled=%v; want it greyed out and saying there is no config", item.Label, item.Enabled)
	}
	if app.press("start") {
		t.Errorf("Start can be pressed although there is no config")
	}

	s.serveSubscription("main", fakeConfig("arrived", nil))
	app.mustPress("Update Config")
	app.waitForStart("Start", true)
	app.mustPress("start")
	s.waitSingBoxRunning()
}

func clipboard(t *testing.T) string {
	t.Helper()
	text, err := user.Run("powershell.exe", "-NoProfile", "-Command", "Get-Clipboard -Raw")
	if err != nil {
		t.Fatalf("read the clipboard: %v: %s", err, text)
	}
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func TestCopyButtons(t *testing.T) {
	s := newScenario(t, false)
	marker := "copy-" + randomToken()
	config := fakeConfig(marker, nil)
	app := s.installed(config)
	app.waitForState("the window should show the config", 15*time.Second, func(state State) (bool, string) {
		return strings.Contains(state.Config, marker), "it shows: " + state.Config
	})

	app.mustPress("Copy Config")
	s.eventually("Copy Config should put the config on the clipboard", 10*time.Second, func() (bool, string) {
		text := clipboard(t)
		return strings.TrimSpace(text) == strings.TrimSpace(config), fmt.Sprintf("the clipboard holds %.120q", text)
	})

	app.mustPress("Copy Logs")
	s.eventually("Copy Logs should put the log on the clipboard", 10*time.Second, func() (bool, string) {
		text := clipboard(t)
		return strings.Contains(text, "Application started"), fmt.Sprintf("the clipboard holds %.120q", text)
	})
}

//go:build windows

package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type App struct {
	s          *scenario
	PID        uint32
	control    string
	spawner    Sys
	stderrPath string
	client     *http.Client
}

type Button struct {
	ID      string  `json:"id"`
	Text    string  `json:"text"`
	Enabled bool    `json:"enabled"`
	X       float32 `json:"x"`
	Y       float32 `json:"y"`
	Width   float32 `json:"width"`
	Height  float32 `json:"height"`
}

type TrayItem struct {
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}

type State struct {
	Buttons []Button   `json:"buttons"`
	Tray    []TrayItem `json:"tray"`
	URL     string     `json:"url"`
	Config  string     `json:"config"`
	Logs    string     `json:"logs"`
}

// Button finds a button by its id ("start", "stop") or, failing that, by its label.
func (state State) Button(name string) Button {
	for _, button := range state.Buttons {
		if button.ID == name {
			return button
		}
	}
	for _, button := range state.Buttons {
		if button.Text == name {
			return button
		}
	}
	return Button{}
}

func (state State) TrayItem(labelPrefix string) TrayItem {
	for _, item := range state.Tray {
		if strings.HasPrefix(item.Label, labelPrefix) {
			return item
		}
	}
	return TrayItem{}
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// launch starts go-sing: as a plain child process, which is what a double click
// gives, or from the elevated agent, which is what "Run as administrator" gives.
func (s *scenario) launch() *App {
	s.t.Helper()
	s.app = s.launchAnother()
	return s.app
}

// launchAnother starts go-sing without making it the scenario's main instance.
func (s *scenario) launchAnother() *App {
	s.t.Helper()
	return s.launchAs(s.admin)
}

func (s *scenario) launchAs(elevated bool) *App {
	s.t.Helper()
	if elevated {
		return s.launchWith(admin)
	}
	return s.launchWith(user)
}

// launchWith starts go-sing through spawner: the tests' user, the agent, or the agent of another user.
func (s *scenario) launchWith(spawner Sys) *App {
	s.t.Helper()
	port := freePort(s.t)
	app := &App{
		s:          s,
		control:    fmt.Sprintf("http://127.0.0.1:%d", port),
		spawner:    spawner,
		stderrPath: filepath.Join(s.home, fmt.Sprintf("go-sing-%d.stderr.log", port)),
		client:     &http.Client{Timeout: scaled(5 * time.Second)},
	}
	pid, err := app.spawner.Spawn(SpawnRequest{
		Exe:    filepath.Join(s.dir, goSingExe),
		Dir:    s.dir,
		Env:    s.automation(port),
		Stderr: app.stderrPath,
	})
	if err != nil {
		s.t.Fatal(err)
	}
	app.PID = pid
	s.launched = append(s.launched, app)
	return app
}

func (a *App) Stderr() string {
	data, _ := os.ReadFile(a.stderrPath)
	return string(data)
}

func (a *App) crash() string {
	stderr := a.Stderr()
	for _, marker := range []string{"fatal error: ", "panic: "} {
		if at := strings.Index(stderr, marker); at >= 0 {
			return firstLines(stderr[at:], 14)
		}
	}
	return ""
}

func (a *App) exitReason() string {
	result, _ := a.spawner.Wait(a.PID, 0)
	reason := fmt.Sprintf("it exited with code %d", result.Code)
	if crash := a.crash(); crash != "" {
		reason += " after crashing:\n" + indent(crash)
	}
	return reason
}

func firstLines(text string, count int) string {
	lines := strings.SplitN(text, "\n", count+1)
	if len(lines) > count {
		lines = lines[:count]
	}
	return strings.Join(lines, "\n")
}

func (a *App) State() (State, error) {
	var state State
	response, err := a.client.Get(a.control + "/state")
	if err != nil {
		return state, err
	}
	defer response.Body.Close()
	return state, json.NewDecoder(response.Body).Decode(&state)
}

func (a *App) post(path string, query url.Values, body string) (int, error) {
	switch path {
	case "/tap":
		bar.say("press the %s button", query.Get("id")+query.Get("text"))
	case "/tray":
		bar.say("tray menu: %s", query.Get("label"))
	case "/url":
		bar.say("type %s into the URL field", strings.TrimSpace(body))
	}
	response, err := a.client.Post(a.control+path+"?"+query.Encode(), "text/plain", strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	response.Body.Close()
	return response.StatusCode, nil
}

func (a *App) press(button string) (enabled bool) {
	a.s.t.Helper()
	query := url.Values{"text": {button}}
	if button == "start" || button == "stop" {
		query = url.Values{"id": {button}}
	}
	status, err := a.post("/tap", query, "")
	if err != nil {
		a.s.t.Fatalf("press %q: go-sing did not answer: %v", button, err)
	}
	if status == http.StatusNotFound {
		a.s.t.Fatalf("press %q: the window has no such button", button)
	}
	return status == http.StatusNoContent
}

func (a *App) mustPress(button string) {
	a.s.t.Helper()
	if !a.press(button) {
		a.s.t.Fatalf("the %q button is disabled", button)
	}
}

func (a *App) choose(item string) (enabled bool) {
	a.s.t.Helper()
	status, err := a.post("/tray", url.Values{"label": {item}}, "")
	if err != nil {
		a.s.t.Fatalf("tray menu %q: go-sing did not answer: %v", item, err)
	}
	if status == http.StatusNotFound {
		a.s.t.Fatalf("the tray menu has no %q item", item)
	}
	return status == http.StatusNoContent
}

// quit presses a control that ends go-sing; the process may be gone before it answers.
func (a *App) quit(fromTray bool) {
	if fromTray {
		a.post("/tray", url.Values{"label": {"Quit"}}, "")
	} else {
		a.post("/tap", url.Values{"text": {"Quit"}}, "")
	}
}

func (a *App) typeURL(text string) {
	a.s.t.Helper()
	if _, err := a.post("/url", nil, text); err != nil {
		a.s.t.Fatalf("type the subscription URL: go-sing did not answer: %v", err)
	}
}

func (a *App) waitForState(what string, timeout time.Duration, check func(State) (bool, string)) State {
	a.s.t.Helper()
	var last State
	a.s.eventually(what, timeout, func() (bool, string) {
		state, err := a.State()
		if err != nil {
			if !a.running() {
				a.s.t.Fatalf("%s: go-sing is no longer running: %s", what, a.exitReason())
			}
			return false, "go-sing does not answer: " + err.Error()
		}
		last = state
		return check(state)
	})
	return last
}

func (a *App) waitForStart(label string, enabled bool) State {
	a.s.t.Helper()
	return a.waitForState(fmt.Sprintf("the Start button should read %q, enabled=%v", label, enabled), 60*time.Second,
		func(state State) (bool, string) {
			button := state.Button("start")
			return button.Text == label && button.Enabled == enabled,
				fmt.Sprintf("it reads %q, enabled=%v", button.Text, button.Enabled)
		})
}

// connected is what the Start button reads while the VPN runs.
const connected = "Connected"

// waitRunning waits until the window shows the VPN as running: Stop enabled, and
// Start disabled and reading "Connected", which it does not while the VPN is on its way up.
func (a *App) waitRunning() State {
	a.s.t.Helper()
	return a.waitForState("the window should show the VPN as running", 20*time.Second, func(state State) (bool, string) {
		start, stop := state.Button("start"), state.Button("stop")
		return start.Text == connected && !start.Enabled && stop.Enabled,
			fmt.Sprintf("Start reads %q and enabled=%v, Stop enabled=%v", start.Text, start.Enabled, stop.Enabled)
	})
}

func (a *App) waitStopped() State {
	a.s.t.Helper()
	return a.waitForState("the window should show the VPN as stopped", 20*time.Second, func(state State) (bool, string) {
		start, stop := state.Button("start"), state.Button("stop")
		return start.Enabled && !stop.Enabled, fmt.Sprintf("Start enabled=%v, Stop enabled=%v", start.Enabled, stop.Enabled)
	})
}

func (a *App) waitForLog(text string, timeout time.Duration) State {
	a.s.t.Helper()
	return a.waitForState(fmt.Sprintf("the log window should show %q", text), timeout, func(state State) (bool, string) {
		return strings.Contains(state.Logs, text), "it shows:\n" + indent(lastLines(state.Logs, 15))
	})
}

// assertNoConnectionClaimed watches the log window for a while, because a message
// can reach it some seconds after the event it is about.
func (a *App) assertNoConnectionClaimed(although string) {
	a.s.t.Helper()
	a.s.throughout("the log window should not say that the VPN is connected", 8*time.Second, func() (bool, string) {
		logs := a.logs()
		for _, claim := range []string{"VPN connection established", "Connected to server"} {
			if strings.Contains(logs, claim) {
				return false, fmt.Sprintf("it says %q although %s", claim, although)
			}
		}
		return true, ""
	})
}

func (a *App) logs() string {
	a.s.t.Helper()
	state, err := a.State()
	if err != nil {
		a.s.t.Fatalf("go-sing does not answer: %v", err)
	}
	return state.Logs
}

func (a *App) window() (Window, bool) {
	windows, err := admin.Windows()
	if err != nil {
		a.s.t.Fatal(err)
	}
	for _, window := range windows {
		if window.PID == a.PID && strings.HasPrefix(window.Title, windowTitle) {
			return window, true
		}
	}
	return Window{}, false
}

func (a *App) waitWindow(visible bool, timeout time.Duration) Window {
	a.s.t.Helper()
	var found Window
	a.s.eventually(fmt.Sprintf("go-sing's window should be visible=%v", visible), timeout, func() (bool, string) {
		window, ok := a.window()
		if !ok {
			return false, "go-sing has no window"
		}
		found = window
		return window.Visible == visible, fmt.Sprintf("visible=%v", window.Visible)
	})
	return found
}

func (a *App) responsive() (bool, string) {
	window, ok := a.window()
	if !ok {
		return false, "go-sing has no window"
	}
	patience := scaled(3 * time.Second)
	alive, err := admin.WindowResponds(window.Handle, patience)
	if err != nil {
		return false, err.Error()
	}
	if !alive {
		return false, fmt.Sprintf("the window took no message for %v (Windows shows such a window as \"Not responding\")", patience)
	}
	if _, err := a.State(); err != nil {
		return false, "the user interface thread does not answer: " + err.Error()
	}
	return true, ""
}

func (a *App) running() bool {
	result, err := a.spawner.Wait(a.PID, 0)
	return err == nil && !result.Exited
}

func (a *App) waitExit(timeout time.Duration) int {
	a.s.t.Helper()
	result, err := a.spawner.Wait(a.PID, scaled(timeout))
	if err != nil {
		a.s.t.Fatal(err)
	}
	if !result.Exited {
		a.s.t.Fatalf("go-sing is still running %v after it was told to quit", scaled(timeout))
	}
	return result.Code
}

func (a *App) kill() {
	a.s.t.Helper()
	if err := admin.Kill(a.PID); err != nil {
		a.s.t.Fatal(err)
	}
	a.spawner.Wait(a.PID, scaled(10*time.Second))
}

package ui

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

// AutomationEnv names the variable that switches on a loopback HTTP endpoint for
// the end-to-end tests. The window is drawn with OpenGL, so no accessibility tool
// can find its buttons; this endpoint presses them on the UI thread instead, the
// way a click would, and reports what the window shows.
const AutomationEnv = "GO_SING_AUTOMATION"

type automationButton struct {
	// ID is "start" or "stop" for the two buttons whose label changes; empty otherwise.
	ID      string `json:"id,omitempty"`
	Text    string `json:"text"`
	Enabled bool   `json:"enabled"`
	// The button's rectangle inside the window, in pixels, for tests that click with the mouse.
	X      float32 `json:"x"`
	Y      float32 `json:"y"`
	Width  float32 `json:"width"`
	Height float32 `json:"height"`
}

type automationTrayItem struct {
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}

type automationState struct {
	Buttons []automationButton   `json:"buttons"`
	Tray    []automationTrayItem `json:"tray"`
	URL     string               `json:"url"`
	Config  string               `json:"config"`
	Logs    string               `json:"logs"`
}

func (a *App) startAutomation() {
	addr := os.Getenv(AutomationEnv)
	if addr == "" {
		return
	}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		a.Log("Automation endpoint failed to start: " + err.Error())
		return
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/state", a.automationState)
	mux.HandleFunc("/tap", a.automationTap)
	mux.HandleFunc("/tray", a.automationTray)
	mux.HandleFunc("/url", a.automationURL)
	go http.Serve(listener, mux)
}

func (a *App) automationState(w http.ResponseWriter, _ *http.Request) {
	if a.closing.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	var state automationState
	fyne.DoAndWait(func() {
		if a.hidden {
			a.drawLogs()
		}
		scale := a.window.Canvas().Scale()
		for _, button := range a.automationButtons() {
			position := fyne.CurrentApp().Driver().AbsolutePositionForObject(button)
			state.Buttons = append(state.Buttons, automationButton{
				ID:      a.automationButtonID(button),
				Text:    button.Text,
				Enabled: !button.Disabled(),
				X:       position.X * scale,
				Y:       position.Y * scale,
				Width:   button.Size().Width * scale,
				Height:  button.Size().Height * scale,
			})
		}
		for _, item := range automationTrayMenu() {
			if !item.IsSeparator {
				state.Tray = append(state.Tray, automationTrayItem{Label: item.Label, Enabled: !item.Disabled})
			}
		}
		state.URL = a.urlEntry.Text
		state.Config = a.configText.String()
		state.Logs = a.logsText.String()
	})

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(state)
}

// automationTap presses the button named by ?id=... or labelled ?text=..., as a
// click would: a disabled button refuses.
func (a *App) automationTap(w http.ResponseWriter, r *http.Request) {
	id, text := r.URL.Query().Get("id"), r.URL.Query().Get("text")
	status := http.StatusNotFound
	fyne.DoAndWait(func() {
		for _, button := range a.automationButtons() {
			if id != "" && a.automationButtonID(button) != id {
				continue
			}
			if id == "" && button.Text != text {
				continue
			}
			if button.Disabled() {
				status = http.StatusConflict
				return
			}
			button.Tapped(&fyne.PointEvent{})
			status = http.StatusNoContent
			return
		}
	})
	w.WriteHeader(status)
}

// automationTray chooses the tray menu item whose label starts with ?label=...
func (a *App) automationTray(w http.ResponseWriter, r *http.Request) {
	label := r.URL.Query().Get("label")
	status := http.StatusNotFound
	var action func()
	fyne.DoAndWait(func() {
		for _, item := range automationTrayMenu() {
			if item.IsSeparator || !strings.HasPrefix(item.Label, label) {
				continue
			}
			if item.Disabled {
				status = http.StatusConflict
				return
			}
			action = item.Action
			status = http.StatusNoContent
			return
		}
	})
	if action != nil {
		// The system tray runs an item's action as its own call on the UI thread.
		fyne.Do(action)
	}
	w.WriteHeader(status)
}

func (a *App) automationURL(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	fyne.DoAndWait(func() {
		a.urlEntry.SetText(string(body))
	})
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) automationButtons() []*widget.Button {
	var buttons []*widget.Button
	var walk func(object fyne.CanvasObject)
	walk = func(object fyne.CanvasObject) {
		switch o := object.(type) {
		case *widget.Button:
			buttons = append(buttons, o)
		case *fyne.Container:
			for _, child := range o.Objects {
				walk(child)
			}
		case *container.Split:
			walk(o.Leading)
			walk(o.Trailing)
		case *container.Scroll:
			walk(o.Content)
		}
	}
	walk(a.window.Content())
	return buttons
}

func (a *App) automationButtonID(button *widget.Button) string {
	switch button {
	case a.startBtn:
		return "start"
	case a.stopBtn:
		return "stop"
	}
	return ""
}

func automationTrayMenu() []*fyne.MenuItem {
	driver, ok := fyne.CurrentApp().Driver().(interface{ SystemTrayMenu() *fyne.Menu })
	if !ok {
		return nil
	}
	menu := driver.SystemTrayMenu()
	if menu == nil {
		return nil
	}
	return menu.Items
}

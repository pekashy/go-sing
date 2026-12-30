//go:build windows

package e2e

import (
	"fmt"
	"go-sing/internal/appversion"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// The windows of go-sing's installer and uninstaller are Inno Setup's. A test reads what they say and presses their
// buttons through the agent: they run with administrator rights, and Windows lets no program without them reach
// into such a window. The texts are those of Inno Setup's English messages.

// wizardTitle is the title of the installer's window, which names the version that it installs.
var wizardTitle = "Setup - go-sing " + appversion.Number

const (
	// messageBoxClass is the class of the boxes that ask a question or tell the end. They are found by what they
	// say.
	messageBoxClass = "#32770"

	// The headings of the wizard's pages: the last, and the one where Setup says why it cannot go on.
	finishedPage  = "Completing the go-sing Setup Wizard"
	preparingPage = "Preparing to Install"
	cannotGoOn    = "Setup cannot continue"
)

// wizardSteps is what a user who takes what the wizard offers presses on each page. The modern style of the
// wizard leaves the arrow off Inno Setup's "&Next >".
var wizardSteps = map[string]string{
	"Information":             "&Next",
	"Select Additional Tasks": "&Next",
	"Ready to Install":        "&Install",
}

// waitTopWindow waits for a window to be on the screen with that title and class, and with say among its texts;
// what is empty may be anything.
func (s *scenario) waitTopWindow(what, title, class, say string, timeout time.Duration) Window {
	s.t.Helper()
	var found Window
	s.eventually(what, timeout, func() (bool, string) {
		listed, err := admin.Windows()
		if err != nil {
			return false, err.Error()
		}
		var seen []string
		for _, window := range listed {
			if !window.Visible || window.Title == "" {
				continue
			}
			seen = append(seen, fmt.Sprintf("%q (%s)", window.Title, window.Class))
			if (title != "" && window.Title != title) || (class != "" && window.Class != class) {
				continue
			}
			if say == "" || strings.Contains(shownIn(s.controls(window)), say) {
				found = window
				return true, ""
			}
		}
		return false, "the windows on the screen are " + strings.Join(seen, ", ")
	})
	return found
}

func (s *scenario) waitWindowGone(what string, window Window, timeout time.Duration) {
	s.t.Helper()
	s.eventually(what, timeout, func() (bool, string) {
		listed, err := admin.Windows()
		if err != nil {
			return false, err.Error()
		}
		for _, other := range listed {
			if other.Handle == window.Handle && other.Visible {
				return false, "it is still there and says:\n" + indent(shownIn(s.controls(window)))
			}
		}
		return true, ""
	})
}

// controls lists what is in a window: buttons, texts, and what holds them.
func (s *scenario) controls(window Window) []Window {
	s.t.Helper()
	found, err := admin.ChildWindows(window.Handle)
	if err != nil {
		s.t.Fatal(err)
	}
	return found
}

// shownIn is what a window says: the texts of its controls that are on the screen, one a line.
func shownIn(controls []Window) string {
	var texts []string
	for _, control := range controls {
		if control.Visible && strings.TrimSpace(control.Title) != "" {
			texts = append(texts, strings.TrimSpace(control.Title))
		}
	}
	return strings.Join(texts, "\n")
}

// buttonIn finds a button that is on the screen and can be pressed.
func buttonIn(controls []Window, caption string) (Window, bool) {
	for _, control := range controls {
		if control.Visible && control.Enabled && control.Title == caption && strings.Contains(strings.ToLower(control.Class), "button") {
			return control, true
		}
	}
	return Window{}, false
}

// press presses the button with that caption once the window shows it and lets it be pressed.
func (s *scenario) press(window Window, caption string) {
	s.t.Helper()
	var button Window
	s.eventually(fmt.Sprintf("the window %q should offer %q", window.Title, caption), 20*time.Second, func() (bool, string) {
		controls := s.controls(window)
		var ok bool
		button, ok = buttonIn(controls, caption)
		return ok, "it says:\n" + indent(shownIn(controls))
	})
	bar.say("press %s in the window %s", strings.ReplaceAll(caption, "&", ""), window.Title)
	if err := admin.PressButton(button.Handle); err != nil {
		s.t.Fatal(err)
	}
}

// headingOf tells the page of the installer's wizard by its heading, which may have a line break after it.
func headingOf(controls []Window) string {
	for _, control := range controls {
		if !control.Visible {
			continue
		}
		heading := strings.TrimSpace(control.Title)
		if heading == finishedPage || heading == preparingPage || heading == "Installing" {
			return heading
		}
		if _, ok := wizardSteps[heading]; ok {
			return heading
		}
	}
	return ""
}

// clickThroughWizard goes through the installer's wizard as a user who takes what it offers. It returns what each
// page said, by its heading, once the wizard shows its last page or a page where Setup cannot go on, and which of
// the two that is.
func (s *scenario) clickThroughWizard(wizard Window) (said map[string]string, last string) {
	s.t.Helper()
	said = map[string]string{}
	pressed, pressedAt := "", time.Time{}
	deadline := time.Now().Add(scaled(4 * time.Minute))
	for {
		controls := s.controls(wizard)
		page := headingOf(controls)
		if page != "" {
			said[page] = shownIn(controls)
		}
		switch {
		case page == finishedPage:
			return said, page
		case page == preparingPage && strings.Contains(said[page], cannotGoOn):
			return said, page
		}
		// A page that a press did not change is pressed again: the window may have been busy.
		if caption, ok := wizardSteps[page]; ok && (page != pressed || time.Since(pressedAt) > scaled(15*time.Second)) {
			if button, ok := buttonIn(controls, caption); ok {
				bar.say("press %s on the page %s", strings.ReplaceAll(caption, "&", ""), page)
				if err := admin.PressButton(button.Handle); err != nil {
					s.t.Fatal(err)
				}
				pressed, pressedAt = page, time.Now()
			}
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the installer's wizard did not get to its last page within %v; it shows:\n%s", scaled(4*time.Minute), indent(shownIn(controls)))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// placeLibraries puts what go-sing needs on a machine without a graphics card into Program Files before the
// installer runs: the installer's last page starts go-sing before a test could put anything there.
func (i *installation) placeLibraries() {
	i.t.Helper()
	if output, err := admin.Run("cmd.exe", "/C", "mkdir", i.programs); err != nil {
		i.t.Fatalf("make %s: %v: %s", i.programs, err, output)
	}
	for _, name := range []string{"opengl32.dll", "libgallium_wgl.dll"} {
		if output, err := admin.Run("cmd.exe", "/C", "copy", "/Y", filepath.Join(binDir, name), filepath.Join(i.programs, name)); err != nil {
			i.t.Fatalf("copy %s into %s: %v: %s", name, i.programs, err, output)
		}
	}
}

// automation is what go-sing needs to be reached by the tests on that port, and to find this test's server.
func (s *scenario) automation(port int) map[string]string {
	return map[string]string{
		"GO_SING_DELIVERY_URL": s.deliveryURL,
		"GO_SING_AUTOMATION":   fmt.Sprintf("127.0.0.1:%d", port),
		"GALLIUM_DRIVER":       "llvmpipe",
	}
}

// startWizard starts the installer as a double click does, as the user of that Sys: the installer asks Windows for
// administrator rights by itself, and the program that it starts at the end inherits what the installer was started
// with, as the go-sing that the tests reach on that port.
func (i *installation) startWizard(as Sys, port int) (pid uint32) {
	i.t.Helper()
	program := i.installer(setupFolder)
	i.runs++
	i.lastLog = filepath.Join(i.home, fmt.Sprintf("wizard-%d.log", i.runs))
	pid, err := as.Spawn(SpawnRequest{Exe: program, Args: []string{"/LOG=" + i.lastLog}, Dir: binDir, Env: i.automation(port)})
	if err != nil {
		i.t.Fatal(err)
	}
	return pid
}

// exitOf waits for a program that a test started as the user of that Sys, and returns its exit code.
func (s *scenario) exitOf(as Sys, pid uint32, what string, timeout time.Duration) int {
	s.t.Helper()
	result, err := as.Wait(pid, scaled(timeout))
	if err != nil {
		s.t.Fatal(err)
	}
	if !result.Exited {
		as.Kill(pid)
		s.t.Fatalf("%s is still running after %v", what, scaled(timeout))
	}
	return result.Code
}

// startedGoSing waits for the go-sing that the installer's last page started, and makes it the scenario's.
func (i *installation) startedGoSing(as Sys, port int) (*App, Process) {
	i.t.Helper()
	var found Process
	i.eventually("the installer's last page should start go-sing", 30*time.Second, func() (bool, string) {
		running := processesAt(i.t, filepath.Join(i.programs, goSingExe))
		if len(running) != 1 {
			return false, fmt.Sprintf("%d go-sings run from %s", len(running), i.programs)
		}
		found = running[0]
		return true, ""
	})
	if err := as.Adopt(found.PID); err != nil {
		i.t.Fatal(err)
	}
	app := &App{
		s:       i.scenario,
		PID:     found.PID,
		control: fmt.Sprintf("http://127.0.0.1:%d", port),
		spawner: as,
		client:  &http.Client{Timeout: scaled(5 * time.Second)},
	}
	i.launched = append(i.launched, app)
	i.app = app
	return app, found
}

// startUninstaller starts the uninstaller as Windows' list of installed apps does, as the user of that Sys; elevate
// answers Windows' prompt for administrator rights if there is one. It returns once the uninstaller has asked
// whether to remove go-sing and was told yes.
func (i *installation) startUninstaller(as Sys, elevate func()) (pid uint32) {
	i.t.Helper()
	i.runs++
	i.lastLog = filepath.Join(i.home, fmt.Sprintf("uninstall-by-hand-%d.log", i.runs))
	bar.say("run go-sing's uninstaller as its user does")
	pid, err := as.Spawn(SpawnRequest{Exe: i.uninstaller(), Args: []string{"/LOG=" + i.lastLog}, Dir: binDir})
	if err != nil {
		i.t.Fatal(err)
	}
	if elevate != nil {
		elevate()
	}
	question := i.waitTopWindow("the uninstaller should ask whether to remove go-sing", "", messageBoxClass,
		"Are you sure you want to completely remove go-sing and all of its components?", 60*time.Second)
	i.press(question, "&Yes")
	return pid
}

// uninstallByHand runs the uninstaller as a user who wants go-sing gone, and waits until it says that it is.
func (i *installation) uninstallByHand(as Sys, elevate func()) {
	i.t.Helper()
	pid := i.startUninstaller(as, elevate)
	done := i.waitTopWindow("the uninstaller should say that go-sing is gone", "", messageBoxClass,
		"go-sing was successfully removed from your computer.", 2*time.Minute)
	i.press(done, "OK")
	if code := i.exitOf(as, pid, "the uninstaller", 60*time.Second); code != 0 {
		i.t.Fatalf("go-sing's uninstaller ended with code %d", code)
	}
}

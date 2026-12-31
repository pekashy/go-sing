//go:build windows

package e2e

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type dirKind int

const (
	plainDir dirKind = iota
	// oddDir is the kind of folder Windows itself makes: spaces, brackets, Cyrillic.
	oddDir
	// rootDir is the root of a drive, where the folder's path ends in a backslash.
	rootDir
)

// scenario is one test's world: a folder with go-sing in it, and the servers that
// go-sing will find when it looks for its delivery config and its subscription.
type scenario struct {
	t           *testing.T
	started     time.Time
	admin       bool
	name        string
	home        string
	dir         string
	dataDir     string
	content     *ContentServer
	deliveryURL string
	app         *App
	launched    []*App
	pictured    bool
	// reported is set once the test's failure is reported, which a cleanup that runs before the scenario's own may
	// do: one that ends the programs of another user.
	reported bool
	// setup is set in a test that runs go-sing's installer.
	setup *installation
}

var unsafeInName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

var lastScenarioOf string

func newScenario(t *testing.T, elevated bool) *scenario {
	return newScenarioIn(t, elevated, plainDir)
}

func newScenarioIn(t *testing.T, elevated bool, kind dirKind) *scenario {
	t.Helper()
	s := &scenario{t: t, started: time.Now(), admin: elevated, name: unsafeInName.ReplaceAllString(t.Name(), "_")}
	s.endRunIfStuck()
	if left := leftovers(t, "before"); left != "" {
		s.endRunOnSpoiledMachine(left, lastScenarioOf == t.Name())
	}
	lastScenarioOf = t.Name()

	s.home = filepath.Join(workDir, s.name)
	os.RemoveAll(s.home)
	if err := os.MkdirAll(s.home, 0755); err != nil {
		t.Fatal(err)
	}
	switch kind {
	case plainDir:
		s.dir = filepath.Join(s.home, "app")
	case oddDir:
		s.dir = filepath.Join(s.home, "Новая папка (2)", "go sing")
	case rootDir:
		s.dir = rootDrive
		clearRootDrive()
		t.Cleanup(clearRootDrive)
	}
	s.dataDir = filepath.Join(s.dir, dataDirName)
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{goSingExe, "opengl32.dll", "libgallium_wgl.dll"} {
		if err := placeFile(filepath.Join(binDir, name), filepath.Join(s.dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	content, err := newContentServer()
	if err != nil {
		t.Fatal(err)
	}
	s.content = content
	s.deliveryURL = content.URL + "/delivery"

	// Registered before any process is started, so that it runs after their own cleanups.
	t.Cleanup(func() {
		if t.Failed() {
			s.reportFailure()
		} else if *flagRecord && !s.pictured {
			host.screenshot(s.name)
		}
		if *flagRecord {
			host.cut(s.name)
		}
		if left := leftovers(t, "after"); left != "" {
			if !t.Failed() {
				s.reportFailure()
			}
			s.endRunOnSpoiledMachine(left, true)
		}
		// The machine has one Program Files for all tests, so what a test installed there goes with the test.
		if s.setup != nil {
			if left := s.setup.sweep(); left != "" {
				t.Errorf("what the test installed cannot be removed: %s", left)
			}
		}
		content.Close()
		if !t.Failed() {
			os.RemoveAll(s.home)
		}
	})
	if *flagRecord {
		bar.newScenario()
		// Windows draws the strip's new text a moment after it is set, and a film must not open on the test before.
		time.Sleep(200 * time.Millisecond)
		// The film starts only now, when the cleanup that ends it is in place.
		if err := host.film(s.name); err != nil {
			t.Fatal(err)
		}
	}
	if pretended("stuck", t) {
		select {}
	}
	return s
}

func clearRootDrive() {
	for _, name := range []string{goSingExe, "opengl32.dll", "libgallium_wgl.dll", dataDirName} {
		os.RemoveAll(filepath.Join(rootDrive, name))
	}
}

func placeFile(source, target string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	// Windows keeps the files of a program that has just ended locked for a moment.
	for attempt := 0; attempt < 50; attempt++ {
		os.Remove(target)
		if os.Link(source, target) == nil {
			return nil
		}
		if err = os.WriteFile(target, data, 0755); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

func leftovers(t *testing.T, moment string) (cannotBeEnded string) {
	t.Helper()
	deadline := time.Now().Add(scaled(20 * time.Second))
	for {
		processes, err := admin.Processes()
		if err != nil {
			t.Fatal(err)
		}
		var remaining []string
		for _, process := range processes {
			switch strings.ToLower(process.Name) {
			case goSingExe, singBoxExe, "fakebox.exe", "consent.exe":
				if strings.EqualFold(process.Name, "consent.exe") {
					host.pressKey("esc")
				} else {
					admin.Kill(process.PID)
				}
				remaining = append(remaining, fmt.Sprintf("%s (pid %d)", process.Name, process.PID))
			}
		}
		if len(remaining) == 0 {
			if pretended(moment, t) {
				return "a process that -e2e.spoil made up"
			}
			return ""
		}
		if time.Now().After(deadline) {
			return strings.Join(remaining, ", ")
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// modes runs a test with go-sing started normally, where it must ask Windows to elevate sing-box, and with go-sing run as administrator: the two are separate code paths.
func modes(t *testing.T, test func(t *testing.T, elevated bool)) {
	t.Run("user", func(t *testing.T) { test(t, false) })
	t.Run("admin", func(t *testing.T) { test(t, true) })
}

// testLimit is several times what the slowest test takes; one that runs longer is stuck.
const testLimit = 10 * time.Minute

// run.sh goes on in a fresh machine after either of these exit codes.
const (
	exitStuck   = 3
	exitSpoiled = 4
)

// endRunIfStuck keeps one test that never returns from holding up the run for hours.
func (s *scenario) endRunIfStuck() {
	limit := scaled(testLimit)
	if pretended("stuck", s.t) {
		limit = 15 * time.Second
	}
	var ended atomic.Bool
	stuck := time.AfterFunc(limit, func() {
		// The picture must not keep the run from ending: whatever holds up the test may hold it up as well.
		pictured := make(chan struct{})
		go func() {
			defer close(pictured)
			host.screenshot(s.name + "__stuck")
			if *flagRecord {
				host.cut(s.name)
			}
		}()
		late := false
		select {
		case <-pictured:
		case <-time.After(90 * time.Second):
			late = true
		}
		// What a test prints when it ends by itself during the screenshot would land among the lines below and spoil its result and the next test's.
		if ended.Load() {
			return
		}
		if late {
			fmt.Println("    no picture of the screen came within 90 seconds")
		}
		printResult(fmt.Sprintf("--- FAIL: %s (%.2fs)", s.t.Name(), time.Since(s.started).Seconds()))
		fmt.Printf("FAIL: %s did not end within %v, so the run stops here; the stacks of all goroutines follow\n", s.t.Name(), limit)
		pprof.Lookup("goroutine").WriteTo(os.Stdout, 2)
		// Without the closing line that a finished run prints, test2json drops the failure above.
		printResult("FAIL")
		recordExit(exitStuck)
		os.Exit(exitStuck)
	})
	s.t.Cleanup(func() {
		ended.Store(true)
		stuck.Stop()
	})
}

// What a test left and nothing can remove would fail every test that follows, so the run goes on in a fresh machine.
func (s *scenario) endRunOnSpoiledMachine(left string, byThisTest bool) {
	host.screenshot(s.name + "__spoiled")
	if *flagRecord {
		// A film that is still rolling would go on through the start of the fresh machine.
		host.cut(s.name)
	}
	if byThisTest {
		fmt.Printf("    %s cannot be ended after %s, so the run stops here\n", left, s.t.Name())
		printResult(fmt.Sprintf("--- FAIL: %s (%.2fs)", s.t.Name(), time.Since(s.started).Seconds()))
	} else {
		fmt.Printf("    an earlier test left %s, which does not go away, so the run stops before %s\n", left, s.t.Name())
	}
	printResult("FAIL")
	recordExit(exitSpoiled)
	os.Exit(exitSpoiled)
}

// In the test2json mode that run.sh asks for, a result line counts only with this byte in front.
func printResult(line string) {
	if flag.Lookup("test.v").Value.String() == "test2json" {
		line = "\x16" + line
	}
	fmt.Println(line)
}

// Only the first part of a run pretends, or the run would never get past the test.
func pretended(moment string, t *testing.T) bool {
	return *flagDone == "" && *flagSpoil == moment+":"+t.Name()
}

// picture is for the moment that a test is about, and takes it in a recorded run only: any other run keeps pictures of failures.
func (s *scenario) picture() {
	if *flagRecord {
		s.pictureAlways()
	}
}

// pictureAlways is for the few moments that every run keeps, such as a console window that should not be on the screen.
func (s *scenario) pictureAlways() {
	// In a run that is not recorded, the picture of a failure takes this one's place.
	s.pictured = *flagRecord
	host.screenshot(s.name)
}

func (s *scenario) reportFailure() {
	if s.reported {
		return
	}
	s.reported = true
	t := s.t
	if s.pictured {
		host.screenshot(s.name + "__failed")
	} else {
		host.screenshot(s.name)
	}
	if s.app != nil {
		if state, err := s.app.State(); err == nil {
			t.Logf("go-sing's log window at the time of the failure:\n%s", indent(lastLines(state.Logs, 40)))
		} else {
			t.Logf("go-sing did not answer at the time of the failure: %v", err)
		}
		if crash := s.app.crash(); crash != "" {
			t.Logf("go-sing crashed:\n%s", indent(crash))
		} else if stderr := strings.TrimSpace(withoutThreadReports(s.app.Stderr())); stderr != "" {
			t.Logf("go-sing's standard error (wrong-thread reports left out):\n%s", indent(lastLines(stderr, 30)))
		}
	}
	for _, app := range s.launched {
		if crash := app.crash(); app != s.app && crash != "" {
			t.Logf("another go-sing of this test (pid %d) crashed:\n%s", app.PID, indent(crash))
		}
	}
	if log, err := os.ReadFile(s.singBoxLog()); err == nil && len(log) > 0 {
		t.Logf("%s:\n%s", s.singBoxLog(), indent(lastLines(string(log), 20)))
	}
	if s.setup != nil {
		s.setup.reportFailure()
	}
	if processes, err := admin.Processes(); err == nil {
		var lines []string
		for _, process := range processes {
			switch strings.ToLower(process.Name) {
			case goSingExe, singBoxExe, "cmd.exe", "taskkill.exe", "consent.exe", "conhost.exe":
				lines = append(lines, fmt.Sprintf("%-14s pid %-6d parent %-6d elevated=%-5v %s",
					process.Name, process.PID, process.Parent, process.Elevated, process.Path))
			}
		}
		t.Logf("related processes:\n%s", indent(strings.Join(lines, "\n")))
	}
}

func lastLines(text string, count int) string {
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	if len(lines) > count {
		lines = append([]string{fmt.Sprintf("... (%d earlier lines)", len(lines)-count)}, lines[len(lines)-count:]...)
	}
	return strings.Join(lines, "\n")
}

func indent(text string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(text, "\r\n"), "\n", "\n    ")
}

const threadReport = "Error in Fyne call thread"

func withoutThreadReports(stderr string) string {
	var kept []string
	lines := strings.Split(stderr, "\n")
	for i := 0; i < len(lines); i++ {
		if strings.Contains(lines[i], threadReport) {
			i++ // the "From:" line that follows
			continue
		}
		kept = append(kept, lines[i])
	}
	return strings.Join(kept, "\n")
}

// The summary of a run repeats what a test notes, so that a test that passes can still report something.
func (s *scenario) note(format string, args ...any) {
	s.t.Helper()
	s.t.Logf("NOTE: "+format, args...)
}

func (s *scenario) eventually(what string, timeout time.Duration, check func() (bool, string)) {
	s.t.Helper()
	if detail, ok := s.wait(timeout, check); !ok {
		s.t.Fatalf("%s: not within %v: %s", what, scaled(timeout), detail)
	}
}

func (s *scenario) wait(timeout time.Duration, check func() (bool, string)) (string, bool) {
	deadline := time.Now().Add(scaled(timeout))
	for {
		ok, detail := check()
		if ok {
			return detail, true
		}
		if time.Now().After(deadline) {
			return detail, false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (s *scenario) throughout(what string, period time.Duration, check func() (bool, string)) {
	s.t.Helper()
	deadline := time.Now().Add(scaled(period))
	for time.Now().Before(deadline) {
		if ok, detail := check(); !ok {
			s.t.Fatalf("%s: %s", what, detail)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

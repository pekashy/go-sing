//go:build windows

package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go-sing/config"
	"go-sing/internal/elevation"
	"go-sing/internal/layout"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The test program plays three parts: the tests, the supervisor, and (under the
// name sing-box.exe) a sing-box that behaves as its config file says.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == Command {
		// The go-sing.exe that a test starts lies in a folder of that test's, beside the others that it makes.
		if exe, err := os.Executable(); err == nil {
			strayRoot = filepath.Dir(filepath.Dir(exe))
			// An installed go-sing of a test keeps out of the ProgramData of the machine that the tests run on.
			ensureAdminDir = func() (layout.AdminDir, error) {
				return layout.EnsureAdminDirIn(filepath.Join(filepath.Dir(exe), standInProgramData))
			}
		}
		// A test would otherwise wait minutes for a sing-box that is never let up.
		firstRestartPause, restartLimit, slowRefusal = 200*time.Millisecond, 5*time.Second, time.Second
		os.Exit(Main(os.Args[2:]))
	}
	if exe, err := os.Executable(); err == nil && strings.EqualFold(filepath.Base(exe), config.SingBoxExeName) {
		os.Exit(actAsSingBox())
	}
	os.Exit(m.Run())
}

type act struct {
	// Behaviour is "obedient", "stubborn" (ignores the request to shut down),
	// "failing" (exits at once with ExitCode), "chatty" (prints Lines lines first)
	// "refused" (fails after a while as when Windows refuses its network device, the first Refusals times, then obeys)
	// or "not-ready" (fails at once while it makes its network device, every time).
	Behaviour string `json:"behaviour"`
	Lines     int    `json:"lines"`
	ExitCode  int    `json:"exit_code"`
	Refusals  int    `json:"refusals"`
}

const (
	shutDownNote = "shut-down-in-order"
	chatterNote  = "all-lines-written"
	// runsNote gets a dot at each start, because each one is a process of its own.
	runsNote = "runs"
)

func actAsSingBox() int {
	configPath := ""
	for i := 1; i+1 < len(os.Args); i++ {
		if os.Args[i] == "-c" {
			configPath = os.Args[i+1]
		}
	}
	var a act
	data, err := os.ReadFile(configPath)
	if err != nil || json.Unmarshal(data, &a) != nil {
		fmt.Fprintln(os.Stderr, "FATAL[0000] cannot read the config at", configPath)
		return 1
	}
	notes := filepath.Dir(configPath)

	interrupts := make(chan os.Signal, 4)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)

	switch a.Behaviour {
	case "failing":
		fmt.Fprintln(os.Stderr, "FATAL[0000] start service: no luck")
		return a.ExitCode
	case "chatty":
		for i := 1; i <= a.Lines; i++ {
			fmt.Fprintf(os.Stderr, "chatter %d of %d\n", i, a.Lines)
		}
		os.WriteFile(filepath.Join(notes, chatterNote), nil, 0644)
	case "refused":
		runs, _ := os.ReadFile(filepath.Join(notes, runsNote))
		os.WriteFile(filepath.Join(notes, runsNote), append(runs, '.'), 0644)
		if len(runs) < a.Refusals {
			time.Sleep(time.Second)
			fmt.Fprintln(os.Stderr, "WARN[0010] inbound/tun[tun-in]: open interface take too much time to finish!")
			fmt.Fprintln(os.Stderr, "FATAL[0015] start service: start inbound/tun[tun-in]: configure tun interface: Cannot create a file when that file already exists.")
			return 1
		}
	case "not-ready":
		fmt.Fprintln(os.Stderr, "FATAL[0000] start service: start inbound/tun[tun-in]: configure tun interface: Element not found.")
		return 1
	}
	fmt.Fprintln(os.Stderr, "\x1b[36mINFO\x1b[0m[0000] sing-box started (0.00s)")

	for sig := range interrupts {
		if a.Behaviour == "stubborn" {
			fmt.Fprintln(os.Stderr, "WARN[0000] ignoring", sig)
			continue
		}
		fmt.Fprintln(os.Stderr, "INFO[0000] sing-box closed")
		os.WriteFile(filepath.Join(notes, shutDownNote), nil, 0644)
		return 0
	}
	return 0
}

const patience = 60 * time.Second

type stage struct {
	t       *testing.T
	exe     string
	dataDir string
	// handover is what the test gives the supervisor as an installed go-sing's window would; nil for a go-sing
	// that keeps everything beside its program.
	handover *Handover
}

// standInProgramData is the folder beside a test's go-sing.exe that stands for ProgramData.
const standInProgramData = "ProgramData"

func newStage(t *testing.T, a act) *stage {
	t.Helper()
	if !elevation.IsElevated() && os.Getenv("GOSING_TEST_ELEVATION") == "" {
		t.Skip("without administrator rights each of these tests makes Windows ask for them; " +
			"run the tests elevated, or set GOSING_TEST_ELEVATION=1 where the prompt is switched off")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := &stage{t: t, exe: filepath.Join(dir, "go-sing.exe"), dataDir: filepath.Join(dir, config.GoSingDataDir)}
	if err := os.MkdirAll(s.dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{s.exe, s.singBox()} {
		if os.Link(self, target) == nil {
			continue
		}
		data, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	s.direct(a)
	return s
}

func (s *stage) singBox() string { return filepath.Join(s.dataDir, config.SingBoxExeName) }

func (s *stage) configPath() string { return filepath.Join(s.dataDir, config.SingBoxConfigFile) }

func (s *stage) direct(a act) {
	s.t.Helper()
	data, _ := json.Marshal(a)
	if err := os.WriteFile(s.configPath(), data, 0644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *stage) noted(name string) bool {
	_, err := os.Stat(filepath.Join(s.dataDir, name))
	return err == nil
}

func (s *stage) launch() *Session {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	session, err := launch(ctx, s.exe, s.handover)
	if err != nil {
		s.t.Fatalf("launch: %v", err)
	}
	s.t.Cleanup(session.Close)
	return session
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %v", what, patience)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func alive(pid int) bool {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	state, _ := windows.WaitForSingleObject(process, 0)
	return state == uint32(windows.WAIT_TIMEOUT)
}

func await(t *testing.T, session *Session, kind string) (found Event, logBefore []string) {
	t.Helper()
	var lines []string
	timeout := time.After(patience)
	for {
		select {
		case event, open := <-session.Events():
			if !open {
				t.Fatalf("the session ended before a %q message; log so far: %q", kind, lines)
			}
			if event.Kind == kind {
				return event, lines
			}
			if event.Kind == MsgLog {
				lines = append(lines, event.Text)
			} else if event.Kind != MsgStarted && event.Kind != MsgRestarting {
				t.Fatalf("got the message %q %q while waiting for %q; log so far: %q", event.Kind, event.Text, kind, lines)
			}
		case <-timeout:
			t.Fatalf("no %q message within %v; log so far: %q", kind, patience, lines)
		}
	}
}

func awaitLine(t *testing.T, session *Session, text string) []string {
	t.Helper()
	var lines []string
	timeout := time.After(patience)
	for {
		select {
		case event, open := <-session.Events():
			if !open || (event.Kind != MsgLog && event.Kind != MsgStarted && event.Kind != MsgRestarting) {
				t.Fatalf("the session ended (%q %q) before a line with %q; log so far: %q", event.Kind, event.Text, text, lines)
			}
			if event.Kind == MsgLog {
				lines = append(lines, event.Text)
				if strings.Contains(event.Text, text) {
					return lines
				}
			}
		case <-timeout:
			t.Fatalf("no line with %q within %v; log so far: %q", text, patience, lines)
		}
	}
}

func started(t *testing.T, session *Session) int {
	t.Helper()
	event, _ := await(t, session, MsgStarted)
	pid, err := strconv.Atoi(event.Text)
	if err != nil || !alive(pid) {
		t.Fatalf("the supervisor names the process %q, which does not run", event.Text)
	}
	return pid
}

func TestStopLetsSingBoxShutDownInOrder(t *testing.T) {
	s := newStage(t, act{Behaviour: "obedient"})
	session := s.launch()
	pid := started(t, session)
	awaitLine(t, session, "sing-box started")

	session.Stop()
	exited, lines := await(t, session, MsgExited)
	if exited.Text != "0" {
		t.Errorf("sing-box's exit code is reported as %q, want 0", exited.Text)
	}
	if !s.noted(shutDownNote) {
		t.Errorf("sing-box was ended without a chance to shut down; its last lines: %q", lines)
	}
	if last := strings.Join(lines, "\n"); strings.Contains(last, "was ended") {
		t.Errorf("the log says that sing-box was ended by force: %q", lines)
	}
	eventually(t, "sing-box should be gone", func() bool { return !alive(pid) })
}

func TestStopEndsASingBoxThatWillNotGo(t *testing.T) {
	s := newStage(t, act{Behaviour: "stubborn"})
	session := s.launch()
	pid := started(t, session)
	awaitLine(t, session, "sing-box started")

	asked := time.Now()
	session.Stop()
	_, lines := await(t, session, MsgExited)
	if waited := time.Since(asked); waited < gracePeriod-time.Second {
		t.Errorf("sing-box was ended after %v, before its %v to shut down were over", waited, gracePeriod)
	}
	if last := strings.Join(lines, "\n"); !strings.Contains(last, "did not shut down within") {
		t.Errorf("the log does not say that sing-box was ended by force: %q", lines)
	}
	eventually(t, "sing-box should be gone", func() bool { return !alive(pid) })
}

func TestSingBoxEndsWhenGoSingGoesAway(t *testing.T) {
	s := newStage(t, act{Behaviour: "obedient"})
	session := s.launch()
	pid := started(t, session)
	awaitLine(t, session, "sing-box started")

	// What the supervisor sees when go-sing is killed.
	session.Close()
	eventually(t, "sing-box should be gone", func() bool { return !alive(pid) })
	if !s.noted(shutDownNote) {
		t.Errorf("sing-box was ended without a chance to shut down")
	}
}

func TestExitOfSingBoxIsReported(t *testing.T) {
	s := newStage(t, act{Behaviour: "failing", ExitCode: 3})
	session := s.launch()
	exited, lines := await(t, session, MsgExited)
	if exited.Text != "3" {
		t.Errorf("the exit code is reported as %q, want 3", exited.Text)
	}
	if got := strings.Join(lines, "\n"); !strings.Contains(got, "start service: no luck") {
		t.Errorf("sing-box's last words did not arrive; got %q", got)
	}
}

func TestMissingSingBoxIsReported(t *testing.T) {
	s := newStage(t, act{Behaviour: "obedient"})
	// Moved away, not removed: where sing-box.exe is a link to this test, Windows removes no link to a program that runs.
	if err := os.Rename(s.singBox(), s.singBox()+".away"); err != nil {
		t.Fatal(err)
	}
	session := s.launch()
	if failure, _ := await(t, session, MsgError); !strings.Contains(failure.Text, "sing-box") {
		t.Errorf("the failure is reported as %q", failure.Text)
	}
}

func TestOutputIsCleanedAndWrittenToTheLogFile(t *testing.T) {
	s := newStage(t, act{Behaviour: "obedient"})
	session := s.launch()
	started(t, session)
	lines := awaitLine(t, session, "sing-box started")
	if last := lines[len(lines)-1]; last != "INFO[0000] sing-box started (0.00s)" {
		t.Errorf("the line arrived as %q, want it without the colour codes", last)
	}
	session.Stop()
	await(t, session, MsgExited)

	logged, err := os.ReadFile(filepath.Join(s.dataDir, config.SingBoxLogDir, config.SingBoxLogFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"INFO[0000] sing-box started (0.00s)", "INFO[0000] sing-box closed"} {
		if !strings.Contains(string(logged), want) {
			t.Errorf("the log file lacks the line %q; it holds %q", want, logged)
		}
	}
	if strings.Contains(string(logged), "\x1b") {
		t.Errorf("the log file holds colour codes: %q", logged)
	}
}

func TestEarlierLogIsKept(t *testing.T) {
	s := newStage(t, act{Behaviour: "failing"})
	logDir := filepath.Join(s.dataDir, config.SingBoxLogDir)
	for run := 1; run <= keptLogs+3; run++ {
		// The archive's name has the second in it, so two runs in one second share one.
		os.MkdirAll(logDir, 0755)
		stamp := time.Date(2026, 1, 1, 0, 0, run, 0, time.UTC).Format("20060102_150405")
		os.WriteFile(filepath.Join(logDir, config.SingBoxLogFile+"."+stamp), []byte("older"), 0644)
	}
	if err := os.WriteFile(filepath.Join(logDir, config.SingBoxLogFile), []byte("the session before\n"), 0644); err != nil {
		t.Fatal(err)
	}

	session := s.launch()
	await(t, session, MsgExited)

	archives, _ := filepath.Glob(filepath.Join(logDir, config.SingBoxLogFile+".*"))
	if len(archives) != keptLogs {
		t.Errorf("%d earlier logs are kept, want %d: %v", len(archives), keptLogs, archives)
	}
	kept := false
	for _, archive := range archives {
		if data, _ := os.ReadFile(archive); string(data) == "the session before\n" {
			kept = true
		}
	}
	if !kept {
		t.Errorf("the log of the session before is not among the kept ones")
	}
	if now, _ := os.ReadFile(filepath.Join(logDir, config.SingBoxLogFile)); strings.Contains(string(now), "the session before") {
		t.Errorf("the new log starts with the old one's lines: %q", now)
	}
}

func TestBusyOutputDoesNotHoldSingBoxUp(t *testing.T) {
	const lines = 300000
	s := newStage(t, act{Behaviour: "chatty", Lines: lines})
	session := s.launch()

	// Nobody takes the supervisor's messages, as when go-sing's window is frozen, and sing-box must get its lines written all the same.
	eventually(t, "sing-box should get its lines written", func() bool { return s.noted(chatterNote) })

	got := awaitLine(t, session, "sing-box started")
	leftOut := false
	for _, line := range got {
		if strings.Contains(line, "left out") {
			leftOut = true
		}
	}
	if len(got) >= lines || !leftOut {
		t.Errorf("%d of %d lines arrived, and a note about lines left out: %v; want fewer lines and the note", len(got), lines, leftOut)
	}
	session.Stop()
	await(t, session, MsgExited)

	logged, err := os.ReadFile(filepath.Join(s.dataDir, config.SingBoxLogDir, config.SingBoxLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), fmt.Sprintf("chatter %d of %d", lines, lines)) {
		t.Errorf("the log file lacks sing-box's last line")
	}
}

func TestStrayOfAnEarlierRunIsEnded(t *testing.T) {
	s := newStage(t, act{Behaviour: "stubborn"})
	stray := exec.Command(s.singBox(), "run", "-c", s.configPath(), "-D", filepath.Dir(s.exe))
	stray.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := stray.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stray.Process.Kill()
		stray.Wait()
	})
	s.direct(act{Behaviour: "obedient"})

	session := s.launch()
	pid := started(t, session)
	if alive(stray.Process.Pid) {
		t.Errorf("the sing-box that an earlier run left behind still runs beside the new one")
	}
	session.Stop()
	await(t, session, MsgExited)
	eventually(t, "sing-box should be gone", func() bool { return !alive(pid) })
}

// A go-sing that has stopped waiting, as after Quit while Windows still asks, must not get a sing-box that nothing watches.
func TestSingBoxIsNotStartedBeforeGoSingAnswers(t *testing.T) {
	s := newStage(t, act{Behaviour: "chatty", Lines: 1})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	supervisor := exec.Command(s.exe, Command, listener.Addr().String(), "the-token")
	supervisor.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := supervisor.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		supervisor.Wait()
		close(ended)
	}()
	t.Cleanup(func() {
		supervisor.Process.Kill()
		<-ended
	})

	conn, err := acceptSupervisor(listener.(*net.TCPListener), "the-token", usualTimeouts)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	conn.Close()
	select {
	case <-ended:
	case <-time.After(patience):
		t.Fatalf("the supervisor still runs although go-sing hung up on it")
	}
	if code := supervisor.ProcessState.ExitCode(); code != 2 {
		t.Errorf("the supervisor that was not welcomed exited with code %d, want 2", code)
	}
	if s.noted(chatterNote) {
		t.Errorf("sing-box was started for a go-sing that had not answered")
	}
}

func TestLaunchGivesUpWhileWindowsStillAsks(t *testing.T) {
	asked, answered := make(chan struct{}), make(chan struct{})
	usual := startSupervisor
	startSupervisor = func(exe, address, token string) (<-chan struct{}, error) {
		close(asked)
		<-answered
		return nil, elevation.ErrCancelled
	}
	defer func() {
		close(answered)
		startSupervisor = usual
	}()

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := launch(ctx, "go-sing.exe", nil)
		result <- err
	}()
	<-asked
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("launch returned %v, want the context's error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("launch still waits for the answer to Windows' prompt after it was told to give up")
	}
}

func TestSingBoxThatEndsByItselfIsNotSaidToBeEnded(t *testing.T) {
	// The request to stop has to arrive just after sing-box has gone, which does not happen every time.
	for round := 0; round < 12; round++ {
		s := newStage(t, act{Behaviour: "failing", ExitCode: 1})
		session := s.launch()
		awaitLine(t, session, "start service: no luck")
		session.Stop()
		_, lines := await(t, session, MsgExited)
		if last := strings.Join(lines, "\n"); strings.Contains(last, "was ended") {
			t.Fatalf("round %d: the log says that a sing-box that had ended by itself was ended by force: %q", round, lines)
		}
	}
}

func TestSupervisorTalksOnlyToThisMachine(t *testing.T) {
	if _, err := dialApp("192.0.2.1:80"); err == nil || !strings.Contains(err.Error(), "not an address of this machine") {
		t.Errorf("an address elsewhere was not refused: %v", err)
	}
	if _, err := dialApp("localhost:80"); err == nil {
		t.Errorf("a name was accepted in place of an address")
	}
}

// A sing-box in the data folder of another go-sing is go-sing's, as the one that go-sing 1.1 left running in its old folder.
func TestSingBoxOfAnotherGoSingIsEnded(t *testing.T) {
	s := newStage(t, act{Behaviour: "obedient"})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	startSingBoxIn := func(dir string) *exec.Cmd {
		t.Helper()
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		// A copy, not a link: a link would be the same file as this go-sing's own sing-box.exe.
		program, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(dir, config.SingBoxExeName)
		if err := os.WriteFile(exe, program, 0755); err != nil {
			t.Fatal(err)
		}
		configPath := filepath.Join(dir, config.SingBoxConfigFile)
		data, _ := json.Marshal(act{Behaviour: "stubborn"})
		if err := os.WriteFile(configPath, data, 0644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "run", "-c", configPath)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cmd.Process.Kill()
			cmd.Wait()
		})
		return cmd
	}
	elsewhere := t.TempDir()
	goSings := startSingBoxIn(filepath.Join(elsewhere, "old go-sing", config.GoSingDataDir))
	unrelated := startSingBoxIn(filepath.Join(elsewhere, "tools"))
	outside, err := os.MkdirTemp("", "go-sing-of-this-machine")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(outside) })
	// Stands for the VPN of the machine that the tests run on.
	machines := startSingBoxIn(filepath.Join(outside, config.GoSingDataDir))

	listed := map[int]bool{}
	for _, running := range GoSingSingBoxes(s.singBox()) {
		listed[int(running.PID)] = true
	}
	if !listed[goSings.Process.Pid] || listed[unrelated.Process.Pid] {
		t.Errorf("listed %v, want the sing-box of the other go-sing (pid %d) and not the one in no go-sing's folder (pid %d)",
			listed, goSings.Process.Pid, unrelated.Process.Pid)
	}

	session := s.launch()
	// The temporary folder can go by a short name, so the note is matched by the end of the path.
	awaitLine(t, session, fmt.Sprintf(`%s\%s (pid %d)`, config.GoSingDataDir, config.SingBoxExeName, goSings.Process.Pid))
	pid := started(t, session)
	if alive(goSings.Process.Pid) {
		t.Errorf("the sing-box that the go-sing in another folder started still runs beside the new one")
	}
	if !alive(unrelated.Process.Pid) {
		t.Errorf("a sing-box in no go-sing's folder was ended")
	}
	if !alive(machines.Process.Pid) {
		t.Errorf("the test ended a go-sing's sing-box outside its own folders")
	}
	session.Stop()
	await(t, session, MsgExited)
	eventually(t, "sing-box should be gone", func() bool { return !alive(pid) })
}

// Windows refuses a network device for a while after a sing-box that had one was ended by force, as go-sing 1.1's Stop does.
func TestSingBoxIsStartedAgainWhileWindowsRefusesItsDevice(t *testing.T) {
	s := newStage(t, act{Behaviour: "refused", Refusals: 2})
	session := s.launch()
	var pids []string
	var lines []string
	restarts := 0
	timeout := time.After(patience)
	for done := false; !done; {
		select {
		case event, open := <-session.Events():
			switch {
			case !open:
				t.Fatalf("the session ended before sing-box was up; log so far: %q", lines)
			case event.Kind == MsgStarted:
				pids = append(pids, event.Text)
			case event.Kind == MsgRestarting:
				restarts++
			case event.Kind == MsgLog:
				lines = append(lines, event.Text)
				done = strings.Contains(event.Text, StartedLine)
			default:
				t.Fatalf("got the message %q %q before sing-box was up; log so far: %q", event.Kind, event.Text, lines)
			}
		case <-timeout:
			t.Fatalf("sing-box was not up within %v; log so far: %q", patience, lines)
		}
	}
	if len(pids) != 3 || restarts != 2 {
		t.Errorf("sing-box was started %d times (%v) and the supervisor said %d times that it starts it again, want three and two", len(pids), pids, restarts)
	}
	if notes := strings.Count(strings.Join(lines, "\n"), "it starts again in"); notes != 2 {
		t.Errorf("the log says %d times that sing-box starts again, want twice: %q", notes, lines)
	}
	if log, _ := os.ReadFile(filepath.Join(s.dataDir, config.SingBoxLogDir, config.SingBoxLogFile)); strings.Count(string(log), "it starts again in") != 2 {
		t.Errorf("the log file does not have both notes: %q", log)
	}
	session.Stop()
	if exited, _ := await(t, session, MsgExited); exited.Text != "0" {
		t.Errorf("sing-box's exit code is reported as %q, want 0", exited.Text)
	}
}

func TestSingBoxThatWindowsKeepsRefusingIsReported(t *testing.T) {
	s := newStage(t, act{Behaviour: "refused", Refusals: 1000})
	session := s.launch()
	exited, lines := await(t, session, MsgExited)
	if exited.Text != "1" {
		t.Errorf("sing-box's exit code is reported as %q, want 1", exited.Text)
	}
	if notes := strings.Count(strings.Join(lines, "\n"), "it starts again in"); notes < 2 {
		t.Errorf("the log says %d times that sing-box starts again, want it to try a few times: %q", notes, lines)
	}
}

func TestSingBoxThatFailsOtherwiseIsNotStartedAgain(t *testing.T) {
	s := newStage(t, act{Behaviour: "failing", ExitCode: 1})
	session := s.launch()
	exited, lines := await(t, session, MsgExited)
	if exited.Text != "1" {
		t.Errorf("sing-box's exit code is reported as %q, want 1", exited.Text)
	}
	if runs := strings.Count(strings.Join(lines, "\n"), "no luck"); runs != 1 {
		t.Errorf("sing-box ran %d times, want once: %q", runs, lines)
	}
}

func TestHeldLogFileIsOpenedOnceFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "sing-box.log")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(path)
	// As the cmd.exe of go-sing 1.1 holds the file that it sends sing-box's output to.
	held, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if logs, err := openLogFile(path); err == nil {
		logs.Close()
		windows.CloseHandle(held)
		t.Fatal("the log file could be opened while it was held, so this test proves nothing")
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		windows.CloseHandle(held)
	}()
	logs, err := openLogFileWhenFree(path)
	if err != nil {
		t.Fatalf("the log file was not opened once it was free: %v", err)
	}
	logs.Close()
}

func TestSingBoxThatFailsQuicklyIsStartedAgainOnce(t *testing.T) {
	s := newStage(t, act{Behaviour: "not-ready"})
	session := s.launch()
	exited, lines := await(t, session, MsgExited)
	if exited.Text != "1" {
		t.Errorf("sing-box's exit code is reported as %q, want 1", exited.Text)
	}
	if runs := strings.Count(strings.Join(lines, "\n"), "Element not found"); runs != 2 {
		t.Errorf("sing-box ran %d times, want twice: %q", runs, lines)
	}
}

func TestStopDuringAPauseEndsTheSession(t *testing.T) {
	s := newStage(t, act{Behaviour: "refused", Refusals: 1000})
	session := s.launch()
	awaitLine(t, session, "it starts again in")
	session.Stop()
	starts := 0
	timeout := time.After(5 * time.Second)
	for {
		select {
		case event, open := <-session.Events():
			switch {
			case !open:
				t.Fatalf("the session ended without saying how sing-box ended")
			case event.Kind == MsgStarted:
				starts++
			case event.Kind == MsgExited:
				// The Stop can come just after the pause, as the next sing-box starts.
				if starts > 1 {
					t.Errorf("sing-box was started %d times after the Stop", starts)
				}
				return
			}
		case <-timeout:
			t.Fatalf("the session did not end within 5s of a Stop during a pause")
		}
	}
}

// installedStage is a go-sing as its installer puts it in place: the marker and sing-box.exe beside the program, and
// no data folder there.
type installedStage struct {
	*stage
	appDir string
	admin  layout.AdminDir
	user   string
}

func newInstalledStage(t *testing.T, a act) *installedStage {
	t.Helper()
	if !elevation.IsElevated() {
		t.Skip("an installed go-sing's supervisor makes a folder for administrators, which takes administrator rights")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	programData := filepath.Join(dir, standInProgramData)
	if err := os.Mkdir(programData, 0755); err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{"go-sing.exe": program, config.SingBoxExeName: program, layout.Marker: nil} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if !layout.In(dir).Installed {
		t.Fatal("the test's go-sing does not count as installed")
	}
	data, _ := json.Marshal(a)
	user := layout.CurrentUser()
	s := &installedStage{
		stage:  &stage{t: t, exe: filepath.Join(dir, "go-sing.exe"), handover: &Handover{User: user, Config: data}},
		appDir: dir,
		admin:  layout.AdminDir{Root: filepath.Join(programData, "go-sing")},
		user:   user,
	}
	// The notes of the stand-in sing-box go where its config is.
	s.dataDir = filepath.Join(s.admin.Run(), user)
	return s
}

func programOf(t *testing.T, pid int) string {
	t.Helper()
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(process, 0, &name[0], &size); err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(name[:size])
}

func permissionsOf(t *testing.T, path string) string {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return descriptor.String()
}

func sameFile(t *testing.T, one, other string) bool {
	t.Helper()
	first, err := os.Stat(one)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(first, second)
}

func TestInstalledGoSingRunsItsOwnSingBoxWithTheConfigThatItsWindowSent(t *testing.T) {
	s := newInstalledStage(t, act{Behaviour: "obedient"})
	// A folder with a sing-box.exe and a config beside the program, as of a go-sing without an installer: an installed
	// go-sing must not run that sing-box, which a program without administrator rights could have put there.
	bait := filepath.Join(s.appDir, config.GoSingDataDir)
	if err := os.Mkdir(bait, 0755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{config.SingBoxExeName: "not a program", config.SingBoxConfigFile: `{"behaviour": "failing"}`} {
		if err := os.WriteFile(filepath.Join(bait, name), []byte(content), 0755); err != nil {
			t.Fatal(err)
		}
	}

	session := s.launch()
	pid := started(t, session)
	awaitLine(t, session, "sing-box started")
	if program := programOf(t, pid); !sameFile(t, program, filepath.Join(s.appDir, config.SingBoxExeName)) {
		t.Errorf("the sing-box that runs is %s, want the one beside go-sing.exe", program)
	}

	configPath := filepath.Join(s.admin.Run(), s.user, config.SingBoxConfigFile)
	if written, err := os.ReadFile(configPath); err != nil || string(written) != string(s.handover.Config) {
		t.Errorf("sing-box's config at %s holds %q (%v), want what the window sent", configPath, written, err)
	}
	// The config names the user's servers and their passwords.
	for _, path := range []string{configPath, filepath.Dir(configPath), s.admin.Run()} {
		if permissions := permissionsOf(t, path); strings.Contains(permissions, ";BU)") || strings.Contains(permissions, ";WD)") || strings.Contains(permissions, ";AU)") {
			t.Errorf("users can read %s: %s", path, permissions)
		}
	}
	logPath := filepath.Join(s.admin.Logs(), config.SingBoxLogFile)
	eventually(t, "sing-box's lines should be in the log in ProgramData", func() bool {
		logged, _ := os.ReadFile(logPath)
		return strings.Contains(string(logged), "sing-box started")
	})
	found := permissionsOf(t, logPath)
	if strings.Contains(found, ";BU)") || strings.Contains(found, ";WD)") || strings.Contains(found, ";AU)") {
		t.Errorf("every user can read the log of this user's VPN: %s", found)
	}
	// Windows writes some users' names in short, so the permissions are compared with what they should be.
	if err := layout.LetRead(logPath, s.user); err != nil {
		t.Fatal(err)
	}
	if wanted := permissionsOf(t, logPath); found != wanted || strings.Count(wanted, "(A;") != 3 {
		t.Errorf("the log has the permissions %s, want %s: for the administrators, the system and its user", found, wanted)
	}

	session.Stop()
	await(t, session, MsgExited)
	eventually(t, "sing-box should be gone", func() bool { return !alive(pid) })
	if !s.noted(shutDownNote) {
		t.Errorf("sing-box was ended without a chance to shut down, or its working folder is not the user's in ProgramData")
	}
	if _, err := os.Stat(filepath.Join(bait, config.SingBoxLogDir)); err == nil {
		t.Errorf("an installed go-sing wrote a log beside its program")
	}
}

func TestInstalledGoSingKeepsTheLogOfAnEarlierUserToThatUser(t *testing.T) {
	s := newInstalledStage(t, act{Behaviour: "obedient"})
	session := s.launch()
	started(t, session)
	awaitLine(t, session, "sing-box started")
	session.Stop()
	await(t, session, MsgExited)

	logPath := filepath.Join(s.admin.Logs(), config.SingBoxLogFile)
	first := permissionsOf(t, logPath)
	// The next session is another user's, as on a PC that two people use.
	other := "S-1-5-21-1111111111-2222222222-3333333333-1099"
	s.handover = &Handover{User: other, Config: s.handover.Config}
	session = s.launch()
	pid := started(t, session)
	awaitLine(t, session, "sing-box started")
	if now := permissionsOf(t, logPath); !strings.Contains(now, ";;;"+other+")") {
		t.Errorf("the log of the second session has the permissions %s, want its user to read it", now)
	}
	archives, _ := filepath.Glob(logPath + ".*")
	if len(archives) != 1 {
		t.Fatalf("the earlier logs are %q, want the first session's", archives)
	}
	if kept := permissionsOf(t, archives[0]); kept != first || strings.Contains(kept, other) {
		t.Errorf("the first session's log has the permissions %s, want them as they were: %s", kept, first)
	}
	if _, err := os.Stat(filepath.Join(s.admin.Run(), other, config.SingBoxConfigFile)); err != nil {
		t.Errorf("the second user's sing-box has no folder of its own: %v", err)
	}
	session.Stop()
	await(t, session, MsgExited)
	eventually(t, "sing-box should be gone", func() bool { return !alive(pid) })
}

func TestInstalledGoSingStartsNoSingBoxWithoutAConfigFromItsWindow(t *testing.T) {
	cases := map[string]struct {
		handover *Handover
		want     string
	}{
		"nothing was sent":             {nil, "sent no config"},
		"the user is everybody":        {&Handover{User: "WD", Config: []byte(`{"behaviour": "obedient"}`)}, "whose VPN"},
		"the user is no user's name":   {&Handover{User: "somebody", Config: []byte(`{"behaviour": "obedient"}`)}, "whose VPN"},
		"the user leads out of folder": {&Handover{User: `..\..\elsewhere`, Config: []byte(`{"behaviour": "obedient"}`)}, "whose VPN"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := newInstalledStage(t, act{Behaviour: "obedient"})
			// A config beside the program, where the supervisor of a go-sing without an installer would find it.
			beside := filepath.Join(s.appDir, config.GoSingDataDir)
			if err := os.Mkdir(beside, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(beside, config.SingBoxConfigFile), s.handover.Config, 0644); err != nil {
				t.Fatal(err)
			}
			s.handover = c.handover
			session := s.launch()
			if failure, _ := await(t, session, MsgError); !strings.Contains(failure.Text, c.want) {
				t.Errorf("the failure is reported as %q, want it to say %q", failure.Text, c.want)
			}
			if entries, err := os.ReadDir(filepath.Join(s.appDir, standInProgramData)); err != nil || len(entries) > 1 {
				t.Errorf("the supervisor left %v (%v) in ProgramData", entries, err)
			}
		})
	}
}

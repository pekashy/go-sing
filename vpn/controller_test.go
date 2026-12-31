package vpn

import (
	"context"
	"errors"
	"go-sing/config"
	"go-sing/internal/supervisor"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The test program also stands in for sing-box.exe, of which the installer asks the version.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		os.Exit(standInVersion())
	}
	os.Exit(m.Run())
}

const (
	failOnceMark = "version-fails-once"
	failMark     = "version-fails"
	hangMark     = "version-hangs"
)

// standInVersion obeys the marks that a test puts beside the stand-in.
func standInVersion() int {
	exe, _ := os.Executable()
	mark := func(name string) string { return filepath.Join(filepath.Dir(exe), name) }
	if os.Remove(mark(failOnceMark)) == nil {
		return 1
	}
	if _, err := os.Stat(mark(failMark)); err == nil {
		return 1
	}
	if _, err := os.Stat(mark(hangMark)); err == nil {
		time.Sleep(time.Minute)
	}
	return 0
}

type recorder struct {
	mutex sync.Mutex
	lines []string
}

func (r *recorder) Log(message string) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.lines = append(r.lines, message)
}

func (r *recorder) SingBoxLog(line string) { r.Log("[sing-box] " + line) }

func (r *recorder) all() string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return strings.Join(r.lines, "\n")
}

func (r *recorder) count(text string) int {
	return strings.Count(r.all(), text)
}

type fakeSession struct {
	events  chan supervisor.Event
	stopped chan struct{}
	closed  chan struct{}
	once    [2]sync.Once
}

func newFakeSession() *fakeSession {
	return &fakeSession{events: make(chan supervisor.Event, 16), stopped: make(chan struct{}), closed: make(chan struct{})}
}

func (f *fakeSession) Events() <-chan supervisor.Event { return f.events }
func (f *fakeSession) Stop()                           { f.once[0].Do(func() { close(f.stopped) }) }
func (f *fakeSession) Close()                          { f.once[1].Do(func() { close(f.closed) }) }

func (f *fakeSession) send(kind, text string) { f.events <- supervisor.Event{Kind: kind, Text: text} }

func isClosed(channel chan struct{}) bool {
	select {
	case <-channel:
		return true
	default:
		return false
	}
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within 10s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type rig struct {
	t          *testing.T
	controller *Controller
	log        *recorder
	session    *fakeSession
	launches   atomic.Int32
	// handedOver is what the controller gave the supervisor at the last launch.
	handedOver atomic.Pointer[supervisor.Handover]
	// arrive lets the supervisor report in; closed from the start unless a test holds it back.
	arrive    chan struct{}
	launchErr error
	// lateArrival makes the supervisor report in although the controller has given up on it.
	lateArrival bool
}

// newRig makes a controller whose sing-box is installed and configured, and whose
// supervisor is the test.
func newRig(t *testing.T) *rig {
	t.Helper()
	// Not go-sing's own folder name: the supervisor's tests, which can run at the same time, end every sing-box in a folder of that name.
	return newRigWith(t, config.NewFetcherIn(filepath.Join(t.TempDir(), "data")))
}

func newRigWith(t *testing.T, fetcher *config.Fetcher) *rig {
	t.Helper()
	// The tests of other packages, which can run at the same time, run sing-boxes from folders named go-sing-data,
	// as an earlier go-sing leaves them: the look for those would report them in this test's log. The tests of that
	// report give it sing-boxes of their own.
	usual := goSingSingBoxes
	goSingSingBoxes = func(string) []supervisor.Running { return nil }
	t.Cleanup(func() { goSingSingBoxes = usual })
	r := &rig{t: t, log: &recorder{}, session: newFakeSession(), arrive: make(chan struct{})}
	close(r.arrive)
	r.controller = NewController(r.log, fetcher)
	t.Cleanup(func() {
		// Nothing of this test may still be at work when its folder is removed.
		r.controller.cancel()
		select {
		case r.session.events <- supervisor.Event{Kind: supervisor.EventLost}:
		default:
		}
		r.waitFor(Stopped)
	})
	if err := os.WriteFile(r.controller.configPath(), []byte(`{"log": {}}`), 0644); err != nil {
		t.Fatal(err)
	}
	r.controller.singBox = Installed
	r.controller.launch = func(ctx context.Context, handover *supervisor.Handover) (session, error) {
		r.launches.Add(1)
		r.handedOver.Store(handover)
		gaveUp := ctx.Done()
		if r.lateArrival {
			gaveUp = nil
		}
		select {
		case <-r.arrive:
		case <-gaveUp:
			return nil, ctx.Err()
		}
		if r.launchErr != nil {
			return nil, r.launchErr
		}
		return r.session, nil
	}
	return r
}

func (r *rig) waitFor(state State) {
	r.t.Helper()
	eventually(r.t, "the controller should reach state "+[]string{"Stopped", "Starting", "Running", "Stopping"}[state], func() bool {
		return r.controller.Status().State == state
	})
}

func (r *rig) start() {
	r.t.Helper()
	if err := r.controller.StartVPN(); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) startAndRun() {
	r.t.Helper()
	r.start()
	r.session.send(supervisor.MsgStarted, "4242")
	r.session.send(supervisor.MsgLog, "INFO[0000] sing-box started (0.31s)")
	r.waitFor(Running)
}

func TestSessionFromStartToStop(t *testing.T) {
	r := newRig(t)
	var changes atomic.Int32
	r.controller.OnChange(func() { changes.Add(1) })

	r.start()
	if state := r.controller.Status().State; state != Starting {
		t.Fatalf("right after Start the state is %v, want Starting", state)
	}
	r.session.send(supervisor.MsgStarted, "4242")
	r.session.send(supervisor.MsgLog, "INFO[0000] router: updated default interface")
	eventually(t, "sing-box's line should be passed on", func() bool { return r.log.count("router: updated default interface") == 1 })
	if r.log.count("VPN connection established") != 0 || r.controller.Status().State != Starting {
		t.Fatalf("a connection is claimed before sing-box said that it started")
	}
	r.session.send(supervisor.MsgLog, "INFO[0000] sing-box started (0.31s)")
	r.waitFor(Running)
	eventually(t, "the log should say that the connection is established", func() bool {
		return r.log.count("VPN connection established") == 1
	})

	r.controller.StopVPN()
	r.waitFor(Stopping)
	eventually(t, "the supervisor should be asked to stop sing-box", func() bool { return isClosed(r.session.stopped) })
	r.session.send(supervisor.MsgLog, "INFO[0005] sing-box closed")
	r.session.send(supervisor.MsgExited, "0")
	r.waitFor(Stopped)

	eventually(t, "the log should say that the connection is stopped", func() bool {
		return r.log.count("VPN connection stopped") == 1
	})
	if lower := strings.ToLower(r.log.all()); strings.Contains(lower, "error") || strings.Contains(lower, "lost") || strings.Contains(r.log.all(), lostNote) {
		t.Errorf("a session that went well is logged as a failure:\n%s", r.log.all())
	}
	if !strings.Contains(r.log.all(), "[sing-box] INFO[0005] sing-box closed") {
		t.Errorf("sing-box's lines were not passed on:\n%s", r.log.all())
	}
	eventually(t, "the controller should announce a change for each of its four states", func() bool { return changes.Load() >= 4 })
}

// The supervisor of a go-sing without administrator rights arrives only when the
// user has answered Windows' prompt, which may be never.
func TestStopBeforeTheSupervisorHasArrived(t *testing.T) {
	r := newRig(t)
	r.arrive = make(chan struct{})

	r.start()
	r.controller.StopVPN()
	r.waitFor(Stopped)
	eventually(t, "the log should say that the connection is stopped", func() bool {
		return r.log.count("VPN connection stopped") == 1
	})
	if isClosed(r.session.stopped) {
		t.Errorf("a supervisor that never arrived was told to stop")
	}
	if lower := strings.ToLower(r.log.all()); strings.Contains(lower, "error") || strings.Contains(lower, "established") {
		t.Errorf("a start that was called off is logged as something else:\n%s", r.log.all())
	}

	close(r.arrive)
	r.startAndRun()
	if r.launches.Load() != 2 {
		t.Errorf("the supervisor was launched %d times, want twice", r.launches.Load())
	}
}

func TestSupervisorThatArrivesJustAsStopGivesUp(t *testing.T) {
	r := newRig(t)
	r.arrive = make(chan struct{})
	r.lateArrival = true

	r.start()
	r.controller.StopVPN()
	r.waitFor(Stopping)
	close(r.arrive)
	eventually(t, "a supervisor that arrived after all should be told to stop", func() bool { return isClosed(r.session.stopped) })
	r.session.send(supervisor.MsgLog, "INFO[0000] sing-box started (0.31s)")
	r.session.send(supervisor.MsgExited, "0")
	r.waitFor(Stopped)
	eventually(t, "the log should say that the connection is stopped", func() bool {
		return r.log.count("VPN connection stopped") == 1
	})
	if r.log.count("VPN connection established") != 0 {
		t.Errorf("a connection is claimed although Stop was pressed before sing-box ran:\n%s", r.log.all())
	}
}

func TestSingBoxThatFailsToStart(t *testing.T) {
	r := newRig(t)
	r.start()
	r.session.send(supervisor.MsgStarted, "4242")
	r.session.send(supervisor.MsgLog, "FATAL[0000] start service: open tun: Access is denied.")
	r.session.send(supervisor.MsgExited, "1")
	r.waitFor(Stopped)

	eventually(t, "the failure should be logged", func() bool {
		return r.log.count("Error starting VPN: sing-box exited with code 1") == 1
	})
	if r.log.count("VPN connection established") != 0 || r.log.count("open tun: Access is denied") != 1 || r.log.count(lostNote) != 0 {
		t.Errorf("want sing-box's reason and no claim of a connection; the log:\n%s", r.log.all())
	}
}

func TestSingBoxThatDiesWhileRunning(t *testing.T) {
	r := newRig(t)
	var losses atomic.Int32
	r.controller.OnLost(func() { losses.Add(1) })
	r.startAndRun()
	r.session.send(supervisor.MsgExited, "1")
	r.waitFor(Stopped)
	eventually(t, "the loss should be logged, and that traffic goes past the VPN now", func() bool {
		return r.log.count("VPN connection lost: sing-box exited with code 1") == 1 && r.log.count(lostNote) == 1
	})
	eventually(t, "the window should be told of the loss", func() bool { return losses.Load() == 1 })

	// The next session must be a new one.
	r.session = newFakeSession()
	r.startAndRun()
	if r.launches.Load() != 2 {
		t.Errorf("the supervisor was launched %d times, want twice", r.launches.Load())
	}
}

func TestSupervisorThatVanishes(t *testing.T) {
	r := newRig(t)
	var losses atomic.Int32
	r.controller.OnLost(func() { losses.Add(1) })
	r.startAndRun()
	r.session.send(supervisor.EventLost, "")
	r.waitFor(Stopped)
	eventually(t, "the loss should be logged", func() bool {
		return r.log.count("VPN connection lost: the process that runs sing-box is gone") == 1 && r.log.count(lostNote) == 1
	})
	eventually(t, "the window should be told of the loss", func() bool { return losses.Load() == 1 })
	if !isClosed(r.session.closed) {
		t.Errorf("the session was not closed")
	}
}

func TestFailureToLaunchIsReported(t *testing.T) {
	r := newRig(t)
	r.launchErr = errors.New("administrator rights were not granted: the Windows prompt was cancelled")
	r.start()
	r.waitFor(Stopped)
	eventually(t, "the failure should be logged", func() bool {
		return r.log.count("Error starting VPN: administrator rights were not granted") == 1
	})

	r.launchErr = nil
	r.startAndRun()
}

func TestSupervisorThatCannotStartSingBox(t *testing.T) {
	r := newRig(t)
	r.start()
	r.session.send(supervisor.MsgError, "failed to start sing-box: The system cannot find the file specified.")
	r.waitFor(Stopped)
	eventually(t, "the failure should be logged", func() bool {
		return r.log.count("Error starting VPN: failed to start sing-box") == 1
	})
}

func TestStartNeedsSingBoxAndAConfig(t *testing.T) {
	r := newRig(t)
	r.controller.singBox = Missing
	if err := r.controller.StartVPN(); err == nil || !strings.Contains(err.Error(), "sing-box.exe is not available") {
		t.Errorf("without sing-box.exe Start returned %v", err)
	}
	r.controller.singBox = Installed
	os.Remove(r.controller.configPath())
	if err := r.controller.StartVPN(); err == nil || !strings.Contains(err.Error(), "config.json not found") {
		t.Errorf("without a config Start returned %v", err)
	}
	if r.launches.Load() != 0 || r.controller.Status().State != Stopped {
		t.Errorf("a session began although Start was refused")
	}
}

func TestStartDuringASessionDoesNothing(t *testing.T) {
	r := newRig(t)
	r.start()
	r.start()
	r.session.send(supervisor.MsgStarted, "4242")
	r.session.send(supervisor.MsgLog, "INFO[0000] sing-box started (0.31s)")
	r.waitFor(Running)
	r.start()
	r.controller.StopVPN()
	r.start()
	r.session.send(supervisor.MsgExited, "0")
	r.waitFor(Stopped)
	if r.launches.Load() != 1 {
		t.Errorf("the supervisor was launched %d times, want once", r.launches.Load())
	}
}

func TestQuietSingBoxCountsAsRunningAfterAWhile(t *testing.T) {
	defer func(grace time.Duration) { readyGrace = grace }(readyGrace)
	readyGrace = 50 * time.Millisecond

	r := newRig(t)
	r.start()
	r.session.send(supervisor.MsgStarted, "4242")
	r.waitFor(Running)
	eventually(t, "the log should say that sing-box runs without its start message", func() bool {
		return r.log.count("has not said that it started") == 1
	})
	if r.log.count("VPN connection established") != 0 {
		t.Errorf("a connection is claimed although sing-box did not say that it started:\n%s", r.log.all())
	}
}

func TestSingBoxThatIsStartedAgainIsStartingAgain(t *testing.T) {
	defer func(grace time.Duration) { readyGrace = grace }(readyGrace)
	readyGrace = 50 * time.Millisecond

	r := newRig(t)
	r.start()
	r.session.send(supervisor.MsgStarted, "4242")
	r.waitFor(Running)
	// The send of the next message orders this write before the controller reads it.
	readyGrace = time.Minute
	r.session.send(supervisor.MsgLog, "FATAL[0015] start service: start inbound/tun[tun-in]: configure tun interface: Cannot create a file when that file already exists.")
	r.session.send(supervisor.MsgLog, "[sing-box could not make its network device, which Windows may still be taking away from an earlier sing-box; it starts again in 2s]")
	r.session.send(supervisor.MsgRestarting, "")
	r.waitFor(Starting)
	r.session.send(supervisor.MsgStarted, "4243")
	r.session.send(supervisor.MsgLog, "INFO[0000] sing-box started (0.31s)")
	r.waitFor(Running)
	eventually(t, "the log should say that the connection is established", func() bool {
		return r.log.count("VPN connection established") == 1
	})
	if said := r.log.all(); strings.Contains(said, "VPN connection lost") || strings.Contains(said, "Error starting VPN") {
		t.Errorf("a sing-box that was started again was reported as a failure:\n%s", said)
	}
}

func TestShutdownWaitsForSingBoxToEnd(t *testing.T) {
	r := newRig(t)
	r.startAndRun()

	done := make(chan struct{})
	go func() {
		r.controller.Shutdown()
		close(done)
	}()
	eventually(t, "Shutdown should ask the supervisor to stop sing-box", func() bool { return isClosed(r.session.stopped) })
	time.Sleep(50 * time.Millisecond)
	if isClosed(done) {
		t.Fatalf("Shutdown returned while sing-box was still running")
	}
	r.session.send(supervisor.MsgExited, "0")
	eventually(t, "Shutdown should return once sing-box has ended", func() bool { return isClosed(done) })
	if err := r.controller.StartVPN(); err != nil || r.controller.Status().State != Stopped {
		t.Errorf("a session could begin after Shutdown: %v, state %v", err, r.controller.Status().State)
	}
}

func TestShutdownGivesUpOnASilentSupervisor(t *testing.T) {
	defer func(grace time.Duration) { shutdownGrace = grace }(shutdownGrace)
	shutdownGrace = 50 * time.Millisecond

	r := newRig(t)
	r.startAndRun()
	r.controller.Shutdown()
	if !isClosed(r.session.closed) {
		t.Errorf("the connection to a supervisor that did not answer was left open; closing it is what makes it stop sing-box")
	}
}

func TestShutdownWhileTheSupervisorIsOnItsWay(t *testing.T) {
	r := newRig(t)
	r.arrive = make(chan struct{})
	r.start()
	r.controller.Shutdown()
	if state := r.controller.Status().State; state != Stopped {
		t.Errorf("after Shutdown the state is %v, want Stopped", state)
	}
	if lower := strings.ToLower(r.log.all()); strings.Contains(lower, "error") {
		t.Errorf("quitting during a start is logged as a failure:\n%s", r.log.all())
	}
}

func TestPathsAreNextToTheExecutable(t *testing.T) {
	fetcher := config.NewFetcher()
	controller := NewController(&recorder{}, fetcher)
	defer controller.cancel()
	exe, _ := os.Executable()
	dataDir := filepath.Join(filepath.Dir(exe), config.GoSingDataDir)
	if want := filepath.Join(dataDir, config.SingBoxExeName); controller.singBoxPath() != want {
		t.Errorf("sing-box is expected at %q, want %q", controller.singBoxPath(), want)
	}
	if want := filepath.Join(dataDir, config.SingBoxConfigFile); controller.configPath() != want {
		t.Errorf("the config is expected at %q, want %q", controller.configPath(), want)
	}
	if path, err := fetcher.ConfigPath(); err != nil || path != controller.configPath() {
		t.Errorf("the config is saved at %q (%v) and looked for at %q", path, err, controller.configPath())
	}
}

// A go-sing in a folder that the user cannot write to, as in Program Files, must not fall back on the folder it was
// started in: it would delete, download and run files there.
func TestFolderThatCannotBeMade(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write to any folder")
	}
	locked := t.TempDir()
	if err := os.Chmod(locked, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0755) })
	if os.WriteFile(filepath.Join(locked, "probe"), nil, 0644) == nil {
		t.Skip("this system lets the test write to a read-only folder")
	}
	work := t.TempDir()
	t.Chdir(work)
	bait := []string{config.SingBoxExeName, config.SingBoxConfigFile, newSingBoxName, archiveName, licenseName + ".tmp"}
	for _, name := range bait {
		if err := os.WriteFile(name, []byte("the user's own"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	hurry(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, standIn(t)))

	log := &recorder{}
	controller := NewController(log, config.NewFetcherIn(filepath.Join(locked, config.GoSingDataDir)))
	done := make(chan struct{})
	go func() {
		defer close(done)
		controller.LookAfterSingBox()
	}()
	t.Cleanup(func() {
		controller.cancel()
		<-done
	})

	eventually(t, "go-sing should say that it cannot use its folder", func() bool {
		return log.count("Move go-sing.exe to a folder that you can write to") == 1
	})
	if status := controller.Status(); status.SingBox != NoDataFolder {
		t.Errorf("sing-box's availability is %v, want NoDataFolder", status.SingBox)
	}
	if err := controller.StartVPN(); err == nil || !strings.Contains(err.Error(), "data directory") {
		t.Errorf("Start returned %v, want the reason that go-sing has no folder", err)
	}
	time.Sleep(100 * time.Millisecond)
	for _, name := range bait {
		if content, err := os.ReadFile(name); err != nil || string(content) != "the user's own" {
			t.Errorf("%s in the folder that go-sing was started in was changed: %q, %v", name, content, err)
		}
	}
	if entries, _ := os.ReadDir(work); len(entries) != len(bait) {
		t.Errorf("the folder that go-sing was started in holds %d files, want the %d that were there", len(entries), len(bait))
	}
	if d.count("/archive") != 0 {
		t.Errorf("sing-box was downloaded although there is nowhere to put it")
	}
}

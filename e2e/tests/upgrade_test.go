//go:build windows

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests in this file let go-sing 1.1, as released, set up its folder and use the VPN,
// and then put the go-sing built here in its place, as a user who replaces the program does.

const (
	// release11Exe is go-sing 1.1 as released, which run.sh puts next to the test program.
	release11Exe = "go-sing-1.1.exe"
	// release11URL is the delivery config built into go-sing 1.1; it names no default subscription.
	release11URL = "https://raw.githubusercontent.com/pekashy/go-sing/a311c5534eeda63ab8c7c82ecbec5861ff1e2538/delivery/delivery_config.json"
)

type upgrade struct {
	*tunnelScenario
	version string
	archive string
	// main is the subscription that the user typed into go-sing 1.1, if any.
	main string
	// byDefault is the default subscription of the delivery config that the newer go-sing finds.
	byDefault string
	pid11     uint32
	stderr11  string
}

func newUpgrade(t *testing.T, subscribed bool) *upgrade {
	t.Helper()
	s := newScenario(t, false)
	tunnel, err := newTunnel()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tunnel.Close)
	if _, gone := s.wait(90*time.Second, func() (bool, string) { return !tunnelDeviceExists(), "" }); !gone {
		s.endRunOnSpoiledMachine("the network device "+tunInterface, false)
	}
	if body, err := fetch("http://"+tunnelWeb+"/", scaled(3*time.Second)); err == nil {
		t.Fatalf("the address that should exist only behind the VPN answers without it: %q", body)
	}
	u := &upgrade{tunnelScenario: &tunnelScenario{scenario: s, tunnel: tunnel}}

	folder := path.Dir(realArchivePath)
	u.version = strings.TrimSuffix(strings.TrimPrefix(folder, "sing-box-"), "-windows-amd64")
	if u.version == "" || u.version == folder {
		t.Fatalf("the place of the real sing-box in its archive, %s, does not tell its version", realArchivePath)
	}
	delivery := s.release(u.version, realSingBox)
	u.archive = s.archivePath(u.version)

	// Both delivery configs name the same sing-box, as the public one of go-sing 1.1 and the one of a private build do.
	u.byDefault = s.serveSubscription("default", tunnel.SingBoxConfig())
	newer := delivery
	newer.DefaultSubscriptionURL = u.byDefault
	s.content.ServeJSON("/delivery", newer)
	older := delivery
	older.DefaultSubscriptionURL = ""
	u.place11(older)

	if subscribed {
		u.main = s.serveSubscription("main", tunnel.SingBoxConfig())
		// What go-sing 1.1 saves when the user types a URL in and presses Update Config.
		saved, _ := json.MarshalIndent(appConfig{SubscriptionURL: u.main}, "", "  ")
		s.writeData("app_config.json", saved)
	}
	u.run11()
	return u
}

// place11 puts go-sing 1.1 into the folder with the address of this test's server in place of its delivery URL.
func (u *upgrade) place11(delivery Delivery) {
	u.t.Helper()
	program, err := os.ReadFile(filepath.Join(binDir, release11Exe))
	if err != nil {
		u.t.Fatalf("run.sh puts go-sing 1.1 next to the test program: %v", err)
	}
	if count := bytes.Count(program, []byte(release11URL)); count != 1 {
		u.t.Fatalf("go-sing 1.1 holds its delivery URL %d times, want once", count)
	}
	// A Go string keeps its length apart from its bytes, so the new address must be exactly as long as the old one.
	address := u.content.URL + "/delivery-of-1.1/"
	if len(address) > len(release11URL) {
		u.t.Fatalf("the address %s is longer than go-sing 1.1's delivery URL", address)
	}
	address += strings.Repeat("x", len(release11URL)-len(address))
	u.content.ServeJSON(strings.TrimPrefix(address, u.content.URL), delivery)

	// The go-sing.exe in the folder can be a link to the one that the other tests run, which must stay as it is.
	target := filepath.Join(u.dir, goSingExe)
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		u.t.Fatal(err)
	}
	if err := os.WriteFile(target, bytes.Replace(program, []byte(release11URL), []byte(address), 1), 0755); err != nil {
		u.t.Fatal(err)
	}
}

// run11 starts go-sing 1.1 as a double click does and waits until it has installed sing-box and saved the subscription's config.
func (u *upgrade) run11() {
	u.t.Helper()
	u.stderr11 = filepath.Join(u.home, "go-sing-1.1.stderr.log")
	pid, err := user.Spawn(SpawnRequest{
		Exe:    filepath.Join(u.dir, goSingExe),
		Dir:    u.dir,
		Env:    map[string]string{"GALLIUM_DRIVER": "llvmpipe"},
		Stderr: u.stderr11,
	})
	if err != nil {
		u.t.Fatal(err)
	}
	u.pid11 = pid
	// go-sing 1.1 notes the version as soon as it has the delivery config, before the download,
	// and deletes the archive once it has unpacked sing-box.exe from it.
	u.eventually("go-sing 1.1 should install sing-box and note its version", 120*time.Second, func() (bool, string) {
		u.alive11()
		saved := u.savedAppConfig()
		info, err := os.Stat(filepath.Join(u.dataDir, singBoxExe))
		unpacked := err == nil && info.Size() == int64(len(realSingBox))
		_, err = os.Stat(filepath.Join(u.dataDir, "sing-box.zip"))
		archiveLeft := err == nil
		return saved.CurrentSingBoxVersion == u.version && unpacked && !archiveLeft,
			fmt.Sprintf("app_config.json holds %+v; sing-box.exe unpacked: %v; sing-box.zip still there: %v", saved, unpacked, archiveLeft)
	})
	if u.readData(singBoxExe) != string(realSingBox) {
		u.t.Fatalf("the sing-box.exe that go-sing 1.1 installed is not the one in the archive")
	}
	if u.main != "" {
		u.eventually("go-sing 1.1 should save the subscription's config", 30*time.Second, func() (bool, string) {
			u.alive11()
			return u.readData("config.json") == u.tunnel.SingBoxConfig(), fmt.Sprintf("config.json holds %.80q", u.readData("config.json"))
		})
	}
}

func (u *upgrade) alive11() {
	u.t.Helper()
	if !processExists(u.pid11) {
		stderr, _ := os.ReadFile(u.stderr11)
		u.t.Fatalf("go-sing 1.1 has ended; its standard error:\n%s", indent(lastLines(string(stderr), 20)))
	}
}

// start11 starts sing-box as the Start button of a go-sing 1.1 without administrator rights does, and waits until the VPN carries traffic.
func (u *upgrade) start11() Process {
	u.t.Helper()
	logPath := filepath.Join(u.dataDir, "logs", "sing-box.log")
	for try := 1; ; try++ {
		// go-sing 1.1 makes the folder and an empty file before it asks Windows for an elevated cmd.exe that writes into it.
		if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
			u.t.Fatal(err)
		}
		if err := os.WriteFile(logPath, nil, 0644); err != nil {
			u.t.Fatal(err)
		}
		bar.say("start sing-box the way go-sing 1.1 does")
		args := fmt.Sprintf(`/C ""%s" run -c "%s" -D "%s" > "%s" 2>&1"`,
			filepath.Join(u.dataDir, singBoxExe), filepath.Join(u.dataDir, "config.json"), u.dir, logPath)
		if err := runElevated("cmd.exe", args, u.dir); err != nil {
			u.t.Fatal(err)
		}
		var running Process
		gaveUp := false
		detail, ok := u.wait(60*time.Second, func() (bool, string) {
			processes := u.singBoxes()
			if len(processes) == 0 {
				log, _ := os.ReadFile(logPath)
				gaveUp = strings.Contains(string(log), deviceNotReady)
				return gaveUp, "no sing-box from this folder runs"
			}
			running = processes[0]
			body, err := fetch("http://"+tunnelWeb+"/", scaled(5*time.Second))
			if err != nil {
				return false, err.Error()
			}
			return strings.HasPrefix(body, u.tunnel.Greeting), "the answer was " + body
		})
		if !ok {
			u.t.Fatalf("the VPN that go-sing 1.1 starts should carry traffic: %s", detail)
		}
		if !gaveUp {
			if !running.Elevated {
				u.t.Fatalf("the sing-box that go-sing 1.1 starts runs without administrator rights")
			}
			return running
		}
		if try == 3 {
			u.t.Fatalf("sing-box ended by itself at each of %d tries: %s", try, deviceNotReady)
		}
		u.note("sing-box ended by itself at try %d (%s), and is started again", try, deviceNotReady)
	}
}

// stop11 stops the VPN as the Stop button of a go-sing 1.1 without administrator rights does: with an elevated "taskkill /F".
func (u *upgrade) stop11() {
	u.t.Helper()
	bar.say("stop sing-box the way go-sing 1.1 does")
	if err := runElevated("cmd.exe", "/C taskkill /F /IM "+singBoxExe, u.dir); err != nil {
		u.t.Fatal(err)
	}
	u.waitNoSingBox("the Stop of go-sing 1.1 should end sing-box")
}

// quit11 ends go-sing 1.1 and leaves its sing-box as it is, as its Quit in the tray menu does.
func (u *upgrade) quit11() {
	u.t.Helper()
	if err := user.Kill(u.pid11); err != nil {
		u.t.Fatal(err)
	}
	if _, err := user.Wait(u.pid11, scaled(15*time.Second)); err != nil {
		u.t.Fatal(err)
	}
}

// upgrade puts the go-sing built here in place of go-sing 1.1 and starts it, and checks what it makes of 1.1's folder.
func (u *upgrade) upgrade() {
	u.t.Helper()
	if processExists(u.pid11) {
		u.t.Fatalf("go-sing 1.1 still runs, and Windows would not let a user replace its program")
	}
	if err := placeFile(filepath.Join(binDir, goSingExe), filepath.Join(u.dir, goSingExe)); err != nil {
		u.t.Fatal(err)
	}
	fetched := u.content.Hits(u.archive)
	u.tunnelScenario.app = u.launch()
	u.app.waitForStart("Start", true)

	u.eventually("go-sing should look at its delivery config", 30*time.Second, func() (bool, string) {
		return u.content.Hits("/delivery") > 0, "it has not asked for it"
	})
	// The installer and the default subscription both act on the delivery config as soon as it is in.
	time.Sleep(scaled(3 * time.Second))

	want := u.main
	if want == "" {
		want = u.byDefault
	}
	u.app.waitForState("go-sing should keep to the subscription", 30*time.Second, func(state State) (bool, string) {
		saved, singBoxConfig := u.savedAppConfig(), u.readData("config.json")
		return state.URL == want && saved.SubscriptionURL == want && saved.CurrentSingBoxVersion == u.version && singBoxConfig == u.tunnel.SingBoxConfig(),
			fmt.Sprintf("the URL field shows %q, app_config.json holds %+v, want the subscription %s and sing-box %s; config.json holds %.80q",
				state.URL, saved, want, u.version, singBoxConfig)
	})
	if u.main != "" && u.content.Hits("/sub/default") > 0 {
		u.t.Errorf("go-sing fetched the default subscription, although the user has one of their own")
	}
	if again := u.content.Hits(u.archive) - fetched; again > 0 {
		u.t.Errorf("go-sing fetched sing-box %d times, although go-sing 1.1 had installed the version that the delivery config names", again)
	}
	if u.readData(singBoxExe) != string(realSingBox) {
		u.t.Errorf("sing-box.exe is no longer the one that go-sing 1.1 installed")
	}
}

// startAfterUpgrade presses Start and waits for the VPN: a user who has just put the new go-sing in place has no reason to press it again.
func (u *upgrade) startAfterUpgrade() {
	u.t.Helper()
	pressed := time.Now()
	for try := 1; ; try++ {
		reported := strings.Count(u.app.logs(), "Error starting VPN")
		failures := u.deviceFailures()
		u.app.mustPress("start")
		var state State
		detail, ok := u.wait(150*time.Second, func() (bool, string) {
			var err error
			if state, err = u.app.State(); err != nil {
				return false, "go-sing does not answer: " + err.Error()
			}
			start, stop := state.Button("start"), state.Button("stop")
			running := start.Text == "Start" && !start.Enabled && stop.Enabled
			gaveUp := start.Enabled && !stop.Enabled && strings.Count(state.Logs, "Error starting VPN") > reported
			return running || gaveUp, fmt.Sprintf("Start reads %q and enabled=%v, Stop enabled=%v", start.Text, start.Enabled, stop.Enabled)
		})
		if !ok {
			u.t.Fatalf("the window should show the VPN as running or say why not: %s", detail)
		}
		if state.Button("stop").Enabled {
			u.note("the VPN was up %v after Start was pressed", time.Since(pressed).Round(time.Second))
			for _, line := range strings.Split(state.Logs, "\n") {
				if strings.Contains(line, "network device "+tunInterface) {
					u.note("go-sing's log: %s", strings.TrimSpace(line))
				}
			}
			return
		}
		if strings.Count(state.Logs, deviceNotReady) > failures && try < 3 {
			u.note("sing-box ended by itself at try %d (%s), go-sing reported it, and Start is pressed again", try, deviceNotReady)
			continue
		}
		u.t.Fatalf("the first Start after the upgrade did not bring the VPN up; %s; go-sing's log ends:\n%s",
			u.lingering(), indent(lastLines(state.Logs, 14)))
	}
}

// lingering says whether the network device of a sing-box that was ended by force was still there, and for how long.
func (u *upgrade) lingering() string {
	if !tunnelDeviceExists() {
		return "no network device " + tunInterface + " was there by then"
	}
	since := time.Now()
	if _, gone := u.wait(90*time.Second, func() (bool, string) { return !tunnelDeviceExists(), "" }); gone {
		return fmt.Sprintf("the network device %s was still there, and was gone %v later", tunInterface, time.Since(since).Round(time.Second))
	}
	return fmt.Sprintf("the network device %s was still there 90 seconds later", tunInterface)
}

func (u *upgrade) stopAndCheck() {
	u.t.Helper()
	u.app.mustPress("stop")
	u.waitTunnelGone()
	u.app.waitStopped()
}

func TestUpgradeFrom11(t *testing.T) {
	t.Run("without a subscription", func(t *testing.T) {
		u := newUpgrade(t, false)
		u.quit11()
		u.upgrade()
		u.startAfterUpgrade()
		u.waitTrafficFlows()
		u.stopAndCheck()
	})
	t.Run("right after the VPN was stopped in 1.1", func(t *testing.T) {
		u := newUpgrade(t, true)
		u.start11()
		u.stop11()
		u.quit11()
		u.upgrade()
		u.startAfterUpgrade()
		u.waitTrafficFlows()
		u.stopAndCheck()
	})
	t.Run("with the VPN that 1.1 left running", func(t *testing.T) {
		u := newUpgrade(t, true)
		leftover := u.start11()
		u.quit11()
		if !processExists(leftover.PID) {
			t.Fatalf("the sing-box that go-sing 1.1 started (pid %d) should outlive it", leftover.PID)
		}
		u.waitTrafficFlows()
		u.upgrade()
		u.startAfterUpgrade()
		if processExists(leftover.PID) {
			t.Errorf("the sing-box that go-sing 1.1 left still runs (pid %d)", leftover.PID)
		}
		u.waitTrafficFlows()
		if running := u.singBoxes(); len(running) != 1 || running[0].PID == leftover.PID || !running[0].Elevated {
			t.Errorf("want one elevated sing-box that go-sing started, got %+v", running)
		}
		u.stopAndCheck()
	})
}

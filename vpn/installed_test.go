package vpn

import (
	"go-sing/config"
	"go-sing/internal/layout"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newInstalledRig is a rig for a go-sing that its installer put in place: the program's folder, which holds the
// sing-box.exe that came with it unless singBox is nil, and the user's folder are two.
func newInstalledRig(t *testing.T, singBox []byte) (r *rig, appDir string) {
	t.Helper()
	hurry(t)
	usual := damagedRetry
	damagedRetry = 20 * time.Millisecond
	t.Cleanup(func() { damagedRetry = usual })

	appDir = filepath.Join(t.TempDir(), "Program Files", "go-sing")
	if err := os.MkdirAll(appDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, layout.Marker), nil, 0644); err != nil {
		t.Fatal(err)
	}
	place := layout.In(appDir)
	if !place.Installed {
		t.Fatal("the test's go-sing does not count as installed")
	}
	if singBox != nil {
		if err := os.WriteFile(place.SingBox(), singBox, 0755); err != nil {
			t.Fatal(err)
		}
	}
	r = newRigWith(t, config.NewFetcherAt(place, filepath.Join(t.TempDir(), "settings")))
	r.controller.singBox = Checking
	return r, appDir
}

func filesIn(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, " ")
}

func TestInstalledGoSingRunsTheSingBoxThatCameWithIt(t *testing.T) {
	program := standIn(t)
	// The delivery config names another version, which a go-sing without an installer would download.
	d := newDeliveryServer(t, "2.0", zipOf(t, inArchivePath, program))
	r, appDir := newInstalledRig(t, program)
	passedOn := make(chan *config.DeliveryConfig, 1)
	r.controller.OnDeliveryConfig(func(delivery *config.DeliveryConfig) {
		select {
		case passedOn <- delivery:
		default:
		}
	})

	if want := filepath.Join(appDir, config.SingBoxExeName); r.controller.singBoxPath() != want {
		t.Fatalf("sing-box is expected at %q, want %q", r.controller.singBoxPath(), want)
	}
	r.runInBackground(r.controller.LookAfterSingBox)
	eventually(t, "the sing-box that came with go-sing should count as installed", func() bool {
		return r.controller.Status().SingBox == Installed
	})
	// The default subscription is the one thing that an installed go-sing takes from the delivery config.
	select {
	case delivery := <-passedOn:
		if want := d.server.URL + "/subscription"; delivery.DefaultSubscriptionURL != want {
			t.Errorf("the delivery config that was passed on names the subscription %q, want %q", delivery.DefaultSubscriptionURL, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the delivery config was not passed on")
	}

	time.Sleep(200 * time.Millisecond)
	if d.count("/archive") != 0 || d.count("/license") != 0 {
		t.Errorf("an installed go-sing downloaded sing-box: the archive %d times, the licence %d times", d.count("/archive"), d.count("/license"))
	}
	if files := filesIn(t, appDir); files != layout.Marker+" "+config.SingBoxExeName {
		t.Errorf("the program's folder holds %q", files)
	}
	if files := r.dataFiles(); strings.Contains(files, ".exe") || strings.Contains(files, ".zip") || strings.Contains(files, "LICENSE") {
		t.Errorf("the user's folder holds %q", files)
	}
	if settings, _ := r.controller.fetcher.LoadAppConfig(); settings.CurrentSingBoxVersion != "" {
		t.Errorf("the settings name sing-box %q, which is the installer's to choose", settings.CurrentSingBoxVersion)
	}
	if said := strings.ToLower(r.log.all()); strings.Contains(said, "error") || strings.Contains(said, "download") {
		t.Errorf("the log of an installed go-sing whose sing-box runs:\n%s", r.log.all())
	}
}

func TestInstalledGoSingWithoutItsSingBoxAsksToBeInstalledAgain(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	r, appDir := newInstalledRig(t, nil)

	r.runInBackground(r.controller.LookAfterSingBox)
	eventually(t, "a go-sing without its sing-box should count as damaged", func() bool {
		return r.controller.Status().SingBox == Damaged
	})
	eventually(t, "the delivery config should be fetched all the same", func() bool { return d.count("/delivery") > 0 })
	time.Sleep(200 * time.Millisecond)
	if d.count("/archive") != 0 {
		t.Errorf("an installed go-sing downloaded a sing-box into a folder that it must not write to")
	}
	if r.log.count("Install go-sing again") != 1 || !strings.Contains(r.log.all(), filepath.Join(appDir, config.SingBoxExeName)) {
		t.Errorf("the log does not say once what is missing and what to do:\n%s", r.log.all())
	}
	if err := r.controller.StartVPN(); err == nil {
		t.Errorf("the VPN was started without a sing-box")
	}

	// The installer, or the virus scanner that took the file, puts it back.
	if err := os.WriteFile(filepath.Join(appDir, config.SingBoxExeName), program, 0755); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the sing-box that is back should count as installed", func() bool {
		return r.controller.Status().SingBox == Installed
	})
}

func TestInstalledGoSingWhoseSingBoxDoesNotRun(t *testing.T) {
	newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, standIn(t)))
	r, appDir := newInstalledRig(t, notAProgram)

	r.runInBackground(r.controller.LookAfterSingBox)
	eventually(t, "a go-sing whose sing-box does not run should count as damaged", func() bool {
		return r.controller.Status().SingBox == Damaged && r.log.count("Install go-sing again") == 1
	})
	time.Sleep(200 * time.Millisecond)
	if content, _ := os.ReadFile(filepath.Join(appDir, config.SingBoxExeName)); string(content) != string(notAProgram) {
		t.Errorf("an installed go-sing replaced its sing-box.exe")
	}
	// The file is tried again and again, and the log says only once what is wrong.
	if r.log.count("Install go-sing again") != 1 {
		t.Errorf("the log repeats itself:\n%s", r.log.all())
	}
}

func TestInstalledGoSingWhoseSingBoxIsTakenAway(t *testing.T) {
	program := standIn(t)
	newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	r, appDir := newInstalledRig(t, program)

	r.runInBackground(r.controller.LookAfterSingBox)
	eventually(t, "the sing-box that came with go-sing should count as installed", func() bool {
		return r.controller.Status().SingBox == Installed
	})
	takeAway(t, filepath.Join(appDir, config.SingBoxExeName))
	eventually(t, "a sing-box that was taken away should make go-sing count as damaged", func() bool {
		return r.controller.Status().SingBox == Damaged && r.log.count("Install go-sing again") == 1
	})
}

func TestInstalledGoSingHandsItsConfigOver(t *testing.T) {
	r, _ := newInstalledRig(t, standIn(t))
	r.controller.singBox = Installed
	body := "{\n  \"log\": {\"level\": \"info\"},\n  \"note\": \"as the subscription sent it\"\n}\n"
	if err := os.WriteFile(r.controller.configPath(), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}

	r.startAndRun()
	handover := r.handedOver.Load()
	if handover == nil {
		t.Fatal("the process that runs sing-box got no config from an installed go-sing")
	}
	if string(handover.Config) != body {
		t.Errorf("the config that was handed over is %q, want the file as it is", handover.Config)
	}
	if handover.User != layout.CurrentUser() {
		t.Errorf("the config was handed over for the user %q, want %q", handover.User, layout.CurrentUser())
	}
	r.controller.StopVPN()
	r.session.send("exited", "0")
	r.waitFor(Stopped)

	// A config that cannot be read is told before Windows asks for administrator rights.
	if err := os.Remove(r.controller.configPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.controller.configPath(), 0755); err != nil {
		t.Fatal(err)
	}
	launches := r.launches.Load()
	r.start()
	r.waitFor(Stopped)
	eventually(t, "go-sing should say that it cannot read the config", func() bool {
		return r.log.count("Error starting VPN: cannot read "+config.SingBoxConfigFile) == 1
	})
	if r.launches.Load() != launches {
		t.Errorf("the process that runs sing-box was started without a config to give it")
	}
}

func TestGoSingWithoutAnInstallerHandsNothingOver(t *testing.T) {
	r := newRig(t)
	r.startAndRun()
	if handover := r.handedOver.Load(); handover != nil {
		t.Errorf("a go-sing that keeps its config beside its program handed %d bytes over", len(handover.Config))
	}
}

package vpn

import (
	"go-sing/config"
	"go-sing/internal/supervisor"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLeftoversAreReported(t *testing.T) {
	usual := goSingSingBoxes
	t.Cleanup(func() { goSingSingBoxes = usual })
	var askedFor string
	goSingSingBoxes = func(exe string) []supervisor.Running {
		askedFor = exe
		return []supervisor.Running{{PID: 4242, Path: `C:\old\go-sing-data\sing-box.exe`}}
	}
	log := &recorder{}
	controller := NewController(log, config.NewFetcherIn(filepath.Join(t.TempDir(), config.GoSingDataDir)))
	defer controller.cancel()

	controller.ReportLeftovers()
	if askedFor != controller.singBoxPath() {
		t.Errorf("the sing-boxes were looked up for %q, want %q", askedFor, controller.singBoxPath())
	}
	if said := log.all(); !strings.Contains(said, `C:\old\go-sing-data\sing-box.exe (pid 4242)`) || !strings.Contains(said, "Start ends it") {
		t.Errorf("the log says %q, want the sing-box's path and number, and what Start does about it", said)
	}

	goSingSingBoxes = func(string) []supervisor.Running { return nil }
	quiet := &recorder{}
	other := NewController(quiet, config.NewFetcherIn(filepath.Join(t.TempDir(), config.GoSingDataDir)))
	defer other.cancel()
	other.ReportLeftovers()
	if said := quiet.all(); said != "" {
		t.Errorf("with no sing-box left running, the log says %q", said)
	}
}

func TestLeftoversAreReportedBeforeSingBoxIsTriedOut(t *testing.T) {
	usual := goSingSingBoxes
	t.Cleanup(func() { goSingSingBoxes = usual })
	r := newInstallerRig(t, standIn(t), "1.0")
	// The first "sing-box version" takes this mark away.
	r.mark(failOnceMark)
	tried := func() bool {
		_, err := os.Stat(filepath.Join(r.controller.dataDir, failOnceMark))
		return err != nil
	}
	triedFirst := make(chan bool, 1)
	goSingSingBoxes = func(string) []supervisor.Running {
		// A slow look through the processes gives the installer every chance to come first.
		for deadline := time.Now().Add(time.Second); !tried() && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
		triedFirst <- tried()
		return nil
	}

	// What ui/app.go does before the fix.
	go r.controller.ReportLeftovers()
	r.runInstaller()
	select {
	case first := <-triedFirst:
		if first {
			t.Errorf("sing-box was tried out before the look for leftovers, which can take that try for one")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no leftovers were looked for")
	}
	eventually(t, "sing-box should count as installed", func() bool { return r.controller.Status().SingBox == Installed })
}

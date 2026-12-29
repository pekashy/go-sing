package vpn

import (
	"go-sing/config"
	"go-sing/internal/supervisor"
	"path/filepath"
	"strings"
	"testing"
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

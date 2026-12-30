package ui

import (
	"bytes"
	"go-sing/vpn"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
)

func TestTrayShowsWhetherTheVPNIsConnected(t *testing.T) {
	for _, c := range []struct {
		state     vpn.State
		connected bool
		tooltip   string
	}{
		{vpn.Stopped, false, "not connected"},
		{vpn.Starting, false, "connecting"},
		{vpn.Running, true, "connected"},
		{vpn.Stopping, false, "disconnecting"},
	} {
		connected, tooltip := trayStatus(c.state)
		if connected != c.connected || !strings.HasPrefix(tooltip, "Go Sing VPN: "+c.tooltip) {
			t.Errorf("state %d: connected=%v, tooltip %q; want %v and %q", c.state, connected, tooltip, c.connected, c.tooltip)
		}
	}
}

func TestGreyedIcon(t *testing.T) {
	content, err := os.ReadFile("../Icon.png")
	if err != nil {
		t.Fatal(err)
	}
	original, err := png.Decode(bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	icon := greyed(fyne.NewStaticResource("Icon.png", content))
	grey, err := png.Decode(bytes.NewReader(icon.Content()))
	if err != nil {
		t.Fatalf("the greyed icon is not a PNG: %v", err)
	}
	if grey.Bounds() != original.Bounds() {
		t.Fatalf("the greyed icon is %v, the icon %v", grey.Bounds(), original.Bounds())
	}
	coloured := 0
	for y := original.Bounds().Min.Y; y < original.Bounds().Max.Y; y++ {
		for x := original.Bounds().Min.X; x < original.Bounds().Max.X; x++ {
			before := color.NRGBAModel.Convert(original.At(x, y)).(color.NRGBA)
			after := color.NRGBAModel.Convert(grey.At(x, y)).(color.NRGBA)
			if after.R != after.G || after.G != after.B || after.A != before.A {
				t.Fatalf("at %d,%d the greyed icon has %v, from %v", x, y, after, before)
			}
			if before.A > 0 && (before.R != before.G || before.G != before.B) {
				coloured++
			}
		}
	}
	if coloured == 0 {
		t.Errorf("the icon has no colours, so the test shows nothing")
	}

	notPNG := fyne.NewStaticResource("icon.svg", []byte("<svg/>"))
	if greyed(notPNG) != notPNG {
		t.Errorf("an icon that is not a PNG was not left as it is")
	}
}

func TestConfigIsIndented(t *testing.T) {
	minified := `{"log":{"level":"info"},"outbounds":[{"type":"direct"}]}`
	for name, data := range map[string]string{"plain": minified, "with a byte order mark": "\xef\xbb\xbf" + minified} {
		shown := formatConfig([]byte(data))
		if strings.Contains(shown, "\xef\xbb\xbf") || !strings.Contains(shown, "\n  \"log\": {\n    \"level\": \"info\"\n  },") {
			t.Errorf("a config %s is shown as %q", name, shown)
		}
	}
	notJSON := "{\n  // a comment\n  \"log\": {},\n}"
	if shown := formatConfig([]byte(notJSON)); shown != notJSON {
		t.Errorf("a config that is not strict JSON is shown as %q, want it as it is", shown)
	}
}

package ui

import (
	"fmt"
	"image/color"
	"math/rand/v2"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

func viewLines() []string {
	lines := []string{
		"[18:02:00] Starting VPN connection...",
		"[sing-box LOG] +0000 2026-12-27 15:04:05 INFO [1000001 0ms] inbound/tun[tun-in]: inbound connection from 172.19.0.1:40001",
		"",
		"[sing-box LOG] awordthatistoolongforthewidthofthewindowandhastobebrokensomewhereinthemiddle и кириллица",
		"{",
		"  \"log\": {\"level\": \"info\"}",
		"}",
	}
	for i := 0; i < 150; i++ {
		switch i % 5 {
		case 0:
			lines = append(lines, fmt.Sprintf("[sing-box LOG] +0000 2026-12-27 15:04:%02d INFO [%d 0ms] inbound/tun[tun-in]: inbound connection from 172.19.0.1:%d", i%60, 1000000+i, 40000+i))
		case 1:
			lines = append(lines, fmt.Sprintf("[18:%02d:00] VPN connection lost: sing-box exited with code %d", i%60, i))
		case 2:
			lines = append(lines, []string{"", "},"}[i/5%2])
		case 3:
			lines = append(lines, fmt.Sprintf("  \"outbound-%d\":\t{\"type\": \"vless\",  \"server\": \"203.0.113.%d\"}  ", i, i))
		default:
			lines = append(lines, strings.Repeat("ш", i))
		}
	}
	return lines
}

// proportionalCode is a theme in which code is drawn with characters of different widths.
type proportionalCode struct{ fyne.Theme }

func (p proportionalCode) Font(style fyne.TextStyle) fyne.Resource {
	style.Monospace = false
	return p.Theme.Font(style)
}

// largerText is a theme whose text is half as large again.
type largerText struct{ fyne.Theme }

func (l largerText) Size(name fyne.ThemeSizeName) float32 {
	if name == theme.SizeNameText {
		return 1.5 * l.Theme.Size(name)
	}
	return l.Theme.Size(name)
}

// otherColour is a theme whose text has another colour, as when Windows turns to dark mode.
type otherColour struct{ fyne.Theme }

func (o otherColour) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	if name == theme.ColorNameForeground {
		return color.NRGBA{R: 0xd0, G: 0x40, B: 0x20, A: 0xff}
	}
	return o.Theme.Color(name, variant)
}

func withThemes(t *testing.T, run func(t *testing.T)) {
	for _, kind := range []struct {
		name  string
		theme fyne.Theme
	}{{"in the monospaced font", nil}, {"in a proportional font", proportionalCode{theme.DefaultTheme()}}} {
		t.Run(kind.name, func(t *testing.T) {
			app := test.NewApp()
			if kind.theme != nil {
				app.Settings().SetTheme(kind.theme)
			}
			run(t)
		})
	}
}

// TestLineViewLooksLikeOneCodeBlock holds the view to its promise, which rests on how the
// toolkit lays out and wraps text and could change with a new version of it.
func TestLineViewLooksLikeOneCodeBlock(t *testing.T) {
	withThemes(t, lineViewLooksLikeOneCodeBlock)
}

func lineViewLooksLikeOneCodeBlock(t *testing.T) {
	view := newLineView()
	block := widget.NewRichText()
	block.Wrapping = fyne.TextWrapWord
	blockScroll := container.NewScroll(block)
	// The labels around the scroll would show any row that is drawn where it is out of sight.
	frame := func(scroll *container.Scroll) fyne.Window {
		window := test.NewWindow(container.NewBorder(widget.NewLabel("Logs:"), widget.NewLabel("Copy Logs"), nil, nil, scroll))
		window.Resize(fyne.NewSize(400, 500))
		return window
	}
	viewWindow, blockWindow := frame(view.scroll), frame(blockScroll)
	scrolls := []*container.Scroll{view.scroll, blockScroll}

	show := func(lines []string) {
		view.setLines(lines)
		block.Segments = []widget.RichTextSegment{&widget.TextSegment{Style: widget.RichTextStyleCodeBlock, Text: strings.Join(lines, "\n")}}
		block.Refresh()
		// The test's canvas does not lay out again by itself, as a window does when a size changes.
		for _, scroll := range scrolls {
			scroll.Refresh()
		}
	}
	compare := func(what string) {
		t.Helper()
		if view.String() != block.String() {
			t.Errorf("%s: the text reads %q, want %q", what, view.String(), block.String())
		}
		if view.MinSize() != block.MinSize() {
			t.Errorf("%s: the view's smallest size is %v, want %v", what, view.MinSize(), block.MinSize())
		}
		if view.scroll.Offset != blockScroll.Offset {
			t.Errorf("%s: the view is scrolled to %v, want %v", what, view.scroll.Offset, blockScroll.Offset)
		}
		want, got := blockWindow.Canvas().Capture(), viewWindow.Canvas().Capture()
		differing := 0
		for y := want.Bounds().Min.Y; y < want.Bounds().Max.Y; y++ {
			for x := want.Bounds().Min.X; x < want.Bounds().Max.X; x++ {
				if want.At(x, y) != got.At(x, y) {
					differing++
				}
			}
		}
		if differing > 0 {
			t.Errorf("%s: %d pixels differ between the view and one code block", what, differing)
		}
		if held := len(test.WidgetRenderer(view).Objects()); held > 60 {
			t.Errorf("%s: the view holds %d objects for its rows in sight", what, held)
		}
	}
	scrollTo := func(offset float32) {
		for _, scroll := range scrolls {
			scroll.ScrollToOffset(fyne.NewPos(0, offset))
		}
	}
	resize := func(size fyne.Size) {
		for _, window := range []fyne.Window{viewWindow, blockWindow} {
			window.Resize(size)
		}
	}

	lines := viewLines()
	show(lines[:7])
	compare("a few lines")
	show(lines)
	compare("more lines than fit")
	for _, offset := range []float32{1, 18.4, 333.3, 1000, 2000.75} {
		scrollTo(offset)
		compare(fmt.Sprintf("scrolled to %v", offset))
	}
	for _, scroll := range scrolls {
		scroll.ScrollToBottom()
	}
	compare("scrolled to the end")
	for _, scroll := range scrolls {
		scroll.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.Delta{DY: 120}})
	}
	compare("after a turn of the mouse wheel")
	resize(fyne.NewSize(300, 700))
	compare("narrower and taller")
	resize(fyne.NewSize(640, 300))
	compare("wider and lower")
	show(append(lines[40:], "[sing-box LOG] one more line"))
	compare("once the oldest lines have gone")
	scrollTo(0)
	compare("back at the top")
	show(lines[:3])
	compare("with fewer lines than fit again")
	show(lines)
	scrollTo(0)
	test.ApplyTheme(t, largerText{fyne.CurrentApp().Settings().Theme()})
	compare("once the text has become larger")
	test.ApplyTheme(t, otherColour{fyne.CurrentApp().Settings().Theme()})
	compare("once the text has another colour")
	show([]string{""})
	compare("with an empty line")
}

func TestLineViewWrapsAsTheToolkitDoes(t *testing.T) {
	withThemes(t, lineViewWrapsAsTheToolkitDoes)
}

func lineViewWrapsAsTheToolkitDoes(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	// Pairs that kerning or ligatures would draw narrower or wider than two characters.
	words := []string{"a", "word", "inbound/tun[tun-in]:", "172.19.0.1:58431", "кириллица", "\t", " ", "",
		"awordthatistoolongforthewidthofthewindowandhastobebrokensomewhereinthemiddle", "{\"type\":", "\"vless\"},",
		"AV", "To", "fi", "ffl", "->", "=>", "!=", "==", "www", "...", "/*", "</", "iiiiii", "WWWWWW", "~`^_|"}
	pad := theme.InnerPadding()
	for i := 0; i < 400; i++ {
		var line strings.Builder
		for n := random.IntN(30); n > 0; n-- {
			line.WriteString(words[random.IntN(len(words))])
			line.WriteString(strings.Repeat(" ", random.IntN(3)))
		}
		width := float32(20 + random.IntN(600))
		block := widget.NewRichText(&widget.TextSegment{Style: widget.RichTextStyleCodeBlock, Text: line.String()})
		block.Wrapping = fyne.TextWrapWord
		block.Resize(fyne.NewSize(width+2*pad, 100))
		var want []string
		for _, object := range test.WidgetRenderer(block).Objects() {
			want = append(want, object.(*canvas.Text).Text)
		}
		view := newLineView()
		view.Resize(fyne.NewSize(width+2*pad, 100))
		view.setLines([]string{line.String()})
		if got := view.rows; strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("%q at a width of %v becomes the rows %q, want %q", line.String(), width, got, want)
		}
	}
}

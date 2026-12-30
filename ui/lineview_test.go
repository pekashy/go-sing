package ui

import (
	"fmt"
	"image/color"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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
		"one line that holds\nanother",
		"a line that ends in a carriage return\r",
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

// otherFont is a theme that draws code in the other one of the default theme's two fonts, at the same size.
type otherFont struct{ fyne.Theme }

func (o otherFont) Font(style fyne.TextStyle) fyne.Resource {
	if !style.Monospace {
		return o.Theme.Font(style)
	}
	monospaced, proportional := theme.DefaultTheme().Font(style), theme.DefaultTheme().Font(fyne.TextStyle{})
	if o.Theme.Font(style) == monospaced {
		return proportional
	}
	return monospaced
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
		viewSize, blockSize := view.MinSize(), block.MinSize()
		view.setLines(lines)
		// go-sing showed no lines as a RichText without segments.
		block.Segments = nil
		if len(lines) > 0 {
			block.Segments = []widget.RichTextSegment{&widget.TextSegment{Style: widget.RichTextStyleCodeBlock, Text: strings.Join(lines, "\n")}}
		}
		block.Refresh()
		// A window lays out again when a smallest size has changed, which the test's canvas does not do by itself.
		if view.MinSize() != viewSize {
			view.scroll.Refresh()
		}
		if block.MinSize() != blockSize {
			blockScroll.Refresh()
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
	show(append(lines[1:], lines[0]))
	compare("with the same rows of other lines")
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
	// Far enough from the end that the scroll stays where it is when the window grows.
	scrollTo(500)
	compare("scrolled up in the lower window")
	resize(fyne.NewSize(640, 700))
	compare("only taller")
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
	test.ApplyTheme(t, otherFont{fyne.CurrentApp().Settings().Theme()})
	compare("once code is drawn in the other font")
	show([]string{""})
	compare("with an empty line")
	show(nil)
	compare("with no lines")
}

func TestLineViewWrapsAsTheToolkitDoes(t *testing.T) {
	withThemes(t, lineViewWrapsAsTheToolkitDoes)
}

func lineViewWrapsAsTheToolkitDoes(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	// Among them are words that kerning or ligatures could draw narrower or wider than their characters one by one.
	words := []string{"a", "word", "inbound/tun[tun-in]:", "172.19.0.1:58431", "кириллица", "\t", " ", "", "\n", "\r",
		"awordthatistoolongforthewidthofthewindowandhastobebrokensomewhereinthemiddle", "{\"type\":", "\"vless\"},",
		"AV", "To", "fi", "ffl", "->", "=>", "!=", "==", "www", "...", "/*", "</", "iiiiii", "WWWWWW", "~`^_|"}
	pad := theme.InnerPadding()
	viewOf := func(line string, width float32) *lineView {
		view := newLineView()
		view.Resize(fyne.NewSize(width+2*pad, 100))
		view.setLines([]string{line})
		return view
	}
	check := func(view *lineView, width float32) {
		t.Helper()
		block := widget.NewRichText(&widget.TextSegment{Style: widget.RichTextStyleCodeBlock, Text: view.String()})
		block.Wrapping = fyne.TextWrapWord
		block.Resize(fyne.NewSize(width+2*pad, 100))
		var want []string
		for _, object := range test.WidgetRenderer(block).Objects() {
			want = append(want, object.(*canvas.Text).Text)
		}
		if got := view.rows; strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("%q at a width of %v becomes the rows %q, want %q", view.String(), width, got, want)
		}
	}
	// In the proportional font this line is as wide as 30 "M"s, though its parts are not as wide as theirs.
	wide := " " + strings.Repeat("W", 29)
	check(viewOf(wide, 89), 89)
	for i := 0; i < 400; i++ {
		var line strings.Builder
		for n := random.IntN(30); n > 0; n-- {
			line.WriteString(words[random.IntN(len(words))])
			line.WriteString(strings.Repeat(" ", random.IntN(3)))
		}
		width := float32(20 + random.IntN(600))
		check(viewOf(line.String(), width), width)
	}
	// What a view knows of its characters' widths must not outlast their font.
	view := viewOf(wide, 89)
	test.ApplyTheme(t, otherFont{fyne.CurrentApp().Settings().Theme()})
	view.Refresh()
	check(view, 89)
}

// A minimised window leaves the view no width. Wrapping its lines for that would make a row of every character, which
// took seconds with a full log, and the view would be wrapped once more when the window comes back.
func TestMinimisedViewKeepsItsRows(t *testing.T) {
	test.NewApp()
	view := newLineView()
	pad := theme.InnerPadding()
	view.Resize(fyne.NewSize(400, 300))
	view.setLines(viewLines())
	before := strings.Join(view.rows, "\x00")

	for _, width := range []float32{0, 2 * pad} {
		view.Resize(fyne.NewSize(width, 300))
		view.Refresh()
		if got := strings.Join(view.rows, "\x00"); got != before {
			t.Errorf("at a width of %v the view has %d rows, want the %d it had", width, len(view.rows), len(strings.Split(before, "\x00")))
		}
	}
	// What arrives meanwhile is wrapped for the width that the view will have again.
	lines := append(viewLines(), "a line that arrived while the window was minimised")
	view.setLines(lines)
	view.Resize(fyne.NewSize(400, 300))
	reference := newLineView()
	reference.Resize(fyne.NewSize(400, 300))
	reference.setLines(lines)
	if got, want := strings.Join(view.rows, "\x00"), strings.Join(reference.rows, "\x00"); got != want || !strings.HasPrefix(got, before) {
		t.Errorf("after the window came back the view has %d rows, want %d", len(view.rows), len(reference.rows))
	}

	if rows := wrap("no room", 0, func(text []rune) float32 { return float32(len(text)) }); len(rows) != 1 || rows[0] != "no room" {
		t.Errorf("at no width a line is wrapped into %q, want it as it is", rows)
	}
}

func TestVeryLongLineIsWrappedQuickly(t *testing.T) {
	test.NewApp()
	var words []string
	for i := 0; i < 2000; i++ {
		words = append(words, []string{"кириллица", "word", "inbound/tun[tun-in]:", "awordthatistoolongforthewidthofthewindow"}[i%4])
	}
	line := strings.Join(words, " ")
	view := newLineView()
	view.Resize(fyne.NewSize(400, 300))

	// Before the line was cut into pieces, its wrapping took about 20 seconds on a small PC.
	limit := 5 * time.Second
	if raceDetector {
		limit *= 10
	}
	began := time.Now()
	view.setLines([]string{"before", line, "after"})
	if took := time.Since(began); took > limit {
		t.Errorf("a line of %d characters took %v to wrap", utf8.RuneCountInString(line), took)
	}
	noSpaces := func(text string) string { return strings.Join(strings.Fields(text), "") }
	if got := noSpaces(strings.Join(view.rows, "")); got != noSpaces("before"+line+"after") {
		t.Errorf("the rows do not hold all of the line: %d characters of %d", utf8.RuneCountInString(got), utf8.RuneCountInString(noSpaces("before"+line+"after")))
	}
	for _, row := range view.rows {
		if width := fyne.MeasureText(row, view.textSize, monospace).Width; width > view.width && utf8.RuneCountInString(row) > 1 {
			t.Fatalf("the row %q is %v wide, more than the view's %v", row, width, view.width)
		}
	}
}

func TestPiecesAreCutBetweenCharacters(t *testing.T) {
	line := "a" + strings.Repeat("я", 2*longestPiece+500)
	cut := pieces(line)
	if len(cut) != 3 || strings.Join(cut, "") != line {
		t.Fatalf("a line of %d characters was cut into %d pieces that hold %d characters", utf8.RuneCountInString(line), len(cut), utf8.RuneCountInString(strings.Join(cut, "")))
	}
	for i, piece := range cut {
		if !utf8.ValidString(piece) || (i < 2 && utf8.RuneCountInString(piece) != longestPiece) {
			t.Errorf("piece %d has %d characters, valid=%v", i, utf8.RuneCountInString(piece), utf8.ValidString(piece))
		}
	}
	if short := strings.Repeat("я", longestPiece); len(pieces(short)) != 1 {
		t.Errorf("a line of exactly %d characters was cut", longestPiece)
	}
}

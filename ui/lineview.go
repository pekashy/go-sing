package ui

import (
	"image/color"
	"strings"
	"unicode"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

var monospace = fyne.TextStyle{Monospace: true}

// longestPiece is the most runes that one piece of a line has when it is wrapped. Wrapping measures the rest of the
// line for each row, so a line of a few thousand characters that are not all as wide as "M" took seconds; a longer
// line is cut into pieces first, which only its rows at the cuts show.
const longestPiece = 1000

// lineView shows lines as one code block of a RichText would, to the pixel wherever a row
// has room for a character, but holds objects only for the rows in sight of its scroll: a
// RichText lays out and paints all of its rows at every change, which kept a processor
// core busy with a full log.
type lineView struct {
	widget.BaseWidget
	scroll *container.Scroll
	lines  []string

	// rows are the lines broken up as the toolkit's word wrapping breaks them at width.
	rows      []string
	wrapped   map[string][]string
	width     float32
	textSize  float32
	font      string
	rowHeight float32
	charWidth float32
	asWide    map[rune]bool
	color     color.Color

	shown   []*canvas.Text
	objects []fyne.CanvasObject
}

func newLineView() *lineView {
	v := &lineView{}
	v.ExtendBaseWidget(v)
	v.scroll = container.NewScroll(v)
	return v
}

func (v *lineView) setLines(lines []string) {
	v.lines = lines
	v.wrapLines()
	v.showRowsInSight()
	canvas.Refresh(v)
}

func (v *lineView) String() string {
	return strings.Join(v.lines, "\n")
}

// Move is how the scroll shows another part of the view, whatever made it do so.
func (v *lineView) Move(position fyne.Position) {
	v.BaseWidget.Move(position)
	v.showRowsInSight()
}

func (v *lineView) CreateRenderer() fyne.WidgetRenderer {
	return &lineViewRenderer{view: v}
}

func (v *lineView) wrapLines() {
	th := v.Theme()
	width := v.Size().Width - 2*th.Size(theme.SizeNameInnerPadding)
	if width <= 0 && v.width > 0 {
		// A minimised window leaves the view no room at all; the rows stay as they were for its return.
		width = v.width
	}
	textSize, font := th.Size(theme.SizeNameText), ""
	if resource := th.Font(monospace); resource != nil {
		font = resource.Name()
	}
	if width != v.width || textSize != v.textSize || font != v.font {
		if textSize != v.textSize || font != v.font {
			v.shown, v.asWide = nil, nil
		}
		v.width, v.textSize, v.font = width, textSize, font
		m := fyne.MeasureText("M", textSize, monospace)
		v.rowHeight, v.charWidth = m.Height, m.Width
		v.wrapped = nil
	}
	wrapped := make(map[string][]string, len(v.lines))
	v.rows = v.rows[:0]
	for _, line := range v.lines {
		rows, ok := wrapped[line]
		if !ok {
			if rows, ok = v.wrapped[line]; !ok {
				for _, part := range strings.Split(line, "\n") {
					for _, piece := range pieces(part) {
						rows = append(rows, wrap(piece, v.width, v.measurer(piece))...)
					}
				}
			}
			wrapped[line] = rows
		}
		v.rows = append(v.rows, rows...)
	}
	v.wrapped = wrapped
}

// measurer measures parts of line as the toolkit does, which takes a whole shaping of the
// text each time: wrapping a line measures it about ten times per row.
func (v *lineView) measurer(line string) func([]rune) float32 {
	measure := func(text []rune) float32 { return fyne.MeasureText(string(text), v.textSize, monospace).Width }
	for _, r := range line {
		if !v.asWideAsM(r, measure) {
			return measure
		}
	}
	// Counting is exact where every character is as wide as "M" and none is kerned, as in a monospaced font; the width of the whole line checks for kerning.
	if measure([]rune(line)) != float32(len(line))*v.charWidth {
		return measure
	}
	return func(text []rune) float32 { return float32(len(text)) * v.charWidth }
}

func (v *lineView) asWideAsM(r rune, measure func([]rune) float32) bool {
	if r < ' ' || r > '~' {
		return false
	}
	wide, known := v.asWide[r]
	if !known {
		if v.asWide == nil {
			v.asWide = make(map[rune]bool)
		}
		wide = measure([]rune{r}) == v.charWidth
		v.asWide[r] = wide
	}
	return wide
}

func (v *lineView) showRowsInSight() {
	if c := theme.ColorForWidget(theme.ColorNameForeground, v); c != v.color {
		v.color, v.shown = c, nil
	}
	pad := v.Theme().Size(theme.SizeNameInnerPadding)
	first, last := 0, 0
	if len(v.rows) > 0 {
		top := -v.Position().Y
		// One row more at either end keeps a row that rounding to pixels would show.
		first = max(0, int((top-pad)/v.rowHeight)-1)
		last = max(first, min(len(v.rows), int((top+v.scroll.Size().Height-pad)/v.rowHeight)+2))
	}

	unused := make(map[string][]*canvas.Text, len(v.shown))
	for _, text := range v.shown {
		unused[text.Text] = append(unused[text.Text], text)
	}
	shown := make([]*canvas.Text, 0, last-first)
	for row := first; row < last; row++ {
		var text *canvas.Text
		if same := unused[v.rows[row]]; len(same) > 0 {
			text, unused[v.rows[row]] = same[0], same[1:]
		} else {
			text = &canvas.Text{Text: v.rows[row], Color: v.color, TextSize: v.textSize, TextStyle: monospace}
		}
		text.Move(fyne.NewPos(pad, pad+float32(row)*v.rowHeight))
		text.Resize(text.MinSize())
		shown = append(shown, text)
	}
	v.shown = shown
	v.objects = make([]fyne.CanvasObject, len(shown))
	for i, text := range shown {
		v.objects[i] = text
	}
}

type lineViewRenderer struct {
	view *lineView
}

func (r *lineViewRenderer) Layout(fyne.Size) {
	r.view.wrapLines()
	r.view.showRowsInSight()
}

// MinSize is that of the RichText, whose width does not count when it wraps.
func (r *lineViewRenderer) MinSize() fyne.Size {
	th := r.view.Theme()
	pad := th.Size(theme.SizeNameInnerPadding)
	height := float32(len(r.view.rows)) * r.view.rowHeight
	if len(r.view.rows) == 0 {
		height = fyne.MeasureText("M", th.Size(theme.SizeNameText), fyne.TextStyle{}).Height
	}
	return fyne.NewSize(2*pad, height+2*pad)
}

func (r *lineViewRenderer) Refresh() {
	r.view.wrapLines()
	r.view.showRowsInSight()
	canvas.Refresh(r.view)
}

func (r *lineViewRenderer) Objects() []fyne.CanvasObject {
	return r.view.objects
}

func (r *lineViewRenderer) Destroy() {}

// pieces cuts a line into pieces of at most longestPiece runes.
func pieces(line string) []string {
	if len(line) <= longestPiece {
		return []string{line}
	}
	var cut []string
	count, start := 0, 0
	for at := range line {
		if count == longestPiece {
			cut = append(cut, line[start:at])
			count, start = 0, at
		}
		count++
	}
	return append(cut, line[start:])
}

// wrap breaks a line into rows as the toolkit's word wrapping does, which a RichText of the same width shows.
func wrap(line string, width float32, measure func([]rune) float32) []string {
	text := []rune(line)
	if width <= 0 || len(text) == 0 {
		return []string{line}
	}
	fits := func(low, high int) bool { return measure(text[low:high]) <= width }
	var rows []string
	low, high := 0, len(text)
	for low < high {
		if fits(low, high) {
			rows = append(rows, string(text[low:high]))
			low, high = high, len(text)
			if low < high && unicode.IsSpace(text[low]) {
				low++
			}
			continue
		}
		fitting := widest(fits, low, high-1) - low
		if fitting < 1 {
			rows = append(rows, string(text[low:low+1]))
			low++
			high = low + 1
			if high > len(text) {
				break
			}
			continue
		}
		space := fitting
		for space >= 0 && !unicode.IsSpace(text[low+space]) {
			space--
		}
		if space < 0 {
			space = fitting
		}
		high = low + max(space, 1)
	}
	return rows
}

// widest is the toolkit's search for the end of the longest row that fits.
func widest(fits func(low, high int) bool, low, maxHigh int) int {
	if low >= maxHigh {
		return low
	}
	if fits(low, maxHigh) {
		return maxHigh
	}
	high := low
	for delta := maxHigh - low; delta > 0; {
		delta /= 2
		if fits(low, high+delta) {
			high += delta
		}
	}
	for high < maxHigh && fits(low, high+1) {
		high++
	}
	return high
}

package ui

import (
	"fmt"
	"go-sing/config"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"fyne.io/fyne/v2/widget"
)

const (
	// maxSingBoxLines bounds sing-box's part of the log view; logs\sing-box.log has all of its lines.
	maxSingBoxLines = 500
	// maxOwnLines bounds go-sing's own part, which a busy sing-box must not push out: these lines are kept nowhere else.
	maxOwnLines   = 300
	maxLineLength = 2000
	// logRefreshDelay gathers the lines of a busy moment into one redraw.
	logRefreshDelay = 200 * time.Millisecond
	maxRefreshDelay = 2 * time.Second

	leftOutNote = "[earlier lines of sing-box are in " + config.SingBoxLogDir + "\\" + config.SingBoxLogFile + "]"
)

type logLine struct {
	// turn orders the lines of both kinds as they came.
	turn uint64
	text string
}

// Any goroutine may add to a logBook.
type logBook struct {
	mutex     sync.Mutex
	turn      uint64
	own       []logLine
	singBox   []logLine
	leftOut   bool
	scheduled bool
	cost      time.Duration
}

// add returns how long to wait before the view is redrawn, or 0 when a redraw is on its way already.
func (b *logBook) add(line string, fromSingBox bool) time.Duration {
	if len(line) > maxLineLength {
		cut := maxLineLength
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		line = line[:cut] + " ..."
	}
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.turn++
	if fromSingBox {
		b.leftOut = keepNewest(&b.singBox, logLine{b.turn, line}, maxSingBoxLines) || b.leftOut
	} else {
		keepNewest(&b.own, logLine{b.turn, line}, maxOwnLines)
	}
	if b.scheduled {
		return 0
	}
	b.scheduled = true
	// On a slow PC the redraws of a busy log would otherwise leave the window no time for anything else.
	return min(max(logRefreshDelay, 3*b.cost), maxRefreshDelay)
}

// keepNewest reports whether older lines had to go.
func keepNewest(lines *[]logLine, line logLine, limit int) bool {
	*lines = append(*lines, line)
	if len(*lines) <= 2*limit {
		return false
	}
	*lines = append((*lines)[:0], (*lines)[len(*lines)-limit:]...)
	return true
}

func (b *logBook) newest() []string {
	own, singBox := lastOf(b.own, maxOwnLines), lastOf(b.singBox, maxSingBoxLines)
	leftOut := b.leftOut || len(singBox) < len(b.singBox)
	lines := make([]string, 0, len(own)+len(singBox)+1)
	for len(own) > 0 || len(singBox) > 0 {
		if len(singBox) == 0 || (len(own) > 0 && own[0].turn < singBox[0].turn) {
			lines = append(lines, own[0].text)
			own = own[1:]
			continue
		}
		if leftOut {
			lines = append(lines, leftOutNote)
			leftOut = false
		}
		lines = append(lines, singBox[0].text)
		singBox = singBox[1:]
	}
	return lines
}

func lastOf(lines []logLine, limit int) []logLine {
	if len(lines) > limit {
		return lines[len(lines)-limit:]
	}
	return lines
}

// take returns the lines for a redraw of the view; the next line that is added asks for the next redraw.
func (b *logBook) take() []string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.scheduled = false
	return b.newest()
}

func (b *logBook) redrawTook(cost time.Duration) {
	b.mutex.Lock()
	b.cost = cost
	b.mutex.Unlock()
}

func (b *logBook) text() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return strings.Join(b.newest(), "\n")
}

func (a *App) Log(message string) {
	a.addLogLine(fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), message), false)
}

func (a *App) SingBoxLog(line string) {
	a.addLogLine("[sing-box LOG] "+line, true)
}

func (a *App) addLogLine(line string, fromSingBox bool) {
	if delay := a.logs.add(line, fromSingBox); delay > 0 {
		time.AfterFunc(delay, func() { a.onUI(a.refreshLogsUI) })
	}
}

// refreshLogsUI leaves a hidden window as it is: showing the window redraws
// the log, and until then no line asks for a redraw.
func (a *App) refreshLogsUI() {
	if !a.hidden {
		a.drawLogs()
	}
}

func (a *App) drawLogs() {
	began := time.Now()
	// A view that shows its end keeps showing it; one that was scrolled up stays where it is.
	atEnd := a.logsScroll.Offset.Y+a.logsScroll.Size().Height >= a.logsScroll.Content.MinSize().Height-1
	setLines(a.logsText, a.logs.take())
	if atEnd {
		a.logsScroll.ScrollToBottom()
	}
	a.logs.redrawTook(time.Since(began))
}

func (a *App) handleCopyLogs() {
	if logs := a.logs.text(); logs != "" {
		a.window.Clipboard().SetContent(logs)
	}
}

// lineStyle is the code block's style made inline, so that every line can be a segment of its own.
var lineStyle = widget.RichTextStyle{
	ColorName: widget.RichTextStyleCodeBlock.ColorName,
	Inline:    true,
	SizeName:  widget.RichTextStyleCodeBlock.SizeName,
	TextStyle: widget.RichTextStyleCodeBlock.TextStyle,
}

// setLines shows lines the way one code block would: with all of them in one
// block, the toolkit's work grows with the square of their number.
func setLines(view *widget.RichText, lines []string) {
	segments := make([]widget.RichTextSegment, len(lines))
	for i, line := range lines {
		if i < len(lines)-1 {
			line += "\n"
		}
		segments[i] = &widget.TextSegment{Style: lineStyle, Text: line}
	}
	view.Segments = segments
	view.Refresh()
}

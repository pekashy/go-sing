package ui

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// maxLogLines bounds what the log view holds; logs\sing-box.log has all of sing-box's lines.
	maxLogLines   = 500
	maxLineLength = 2000
	// logRefreshDelay gathers the lines of a busy moment into one redraw.
	logRefreshDelay = 200 * time.Millisecond
	maxRefreshDelay = 2 * time.Second
)

// logBook holds the lines of the log view; any goroutine may add to it.
type logBook struct {
	mutex     sync.Mutex
	lines     []string
	scheduled bool
	// cost is how long the last redraw took.
	cost time.Duration
}

// add returns how long to wait before the view is redrawn, or 0 when a redraw
// is on its way already.
func (b *logBook) add(line string) time.Duration {
	if len(line) > maxLineLength {
		cut := maxLineLength
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		line = line[:cut] + " ..."
	}
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.lines = append(b.lines, line)
	if len(b.lines) > 2*maxLogLines {
		b.lines = append(b.lines[:0], b.lines[len(b.lines)-maxLogLines:]...)
	}
	if b.scheduled {
		return 0
	}
	b.scheduled = true
	// On a slow PC the redraws of a busy log would otherwise leave the window no time for anything else.
	return min(max(logRefreshDelay, 3*b.cost), maxRefreshDelay)
}

func (b *logBook) newest() []string {
	lines := b.lines
	if len(lines) > maxLogLines {
		lines = lines[len(lines)-maxLogLines:]
	}
	return append([]string(nil), lines...)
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
	a.addLogLine(fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), message))
}

func (a *App) SingBoxLog(line string) {
	a.addLogLine("[sing-box LOG] " + line)
}

func (a *App) addLogLine(line string) {
	if delay := a.logs.add(line); delay > 0 {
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

func (a *App) handleCopyConfig() {
	if a.configBuffer == "" {
		return
	}

	a.window.Clipboard().SetContent(a.configBuffer)
}

func (a *App) handleCopyLogs() {
	if logs := a.logs.text(); logs != "" {
		a.window.Clipboard().SetContent(logs)
	}
}

package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
)

func TestLogBookKeepsTheNewestLines(t *testing.T) {
	for _, kind := range []struct {
		name        string
		fromSingBox bool
		limit       int
	}{
		{"of sing-box", true, maxSingBoxLines},
		{"of go-sing", false, maxOwnLines},
	} {
		t.Run(kind.name, func(t *testing.T) {
			var book logBook
			for i := 0; i < 5*kind.limit; i++ {
				book.add(fmt.Sprint("line ", i), kind.fromSingBox)
				if held := len(book.own) + len(book.singBox); held > 2*kind.limit {
					t.Fatalf("the book holds %d lines", held)
				}
			}
			lines := book.take()
			if kind.fromSingBox {
				if lines[0] != leftOutNote {
					t.Fatalf("the view starts with %q, want the note that says where the earlier lines are", lines[0])
				}
				lines = lines[1:]
			}
			if len(lines) != kind.limit || lines[0] != fmt.Sprint("line ", 4*kind.limit) || lines[len(lines)-1] != fmt.Sprint("line ", 5*kind.limit-1) {
				t.Errorf("the view gets %d lines, from %q to %q; want the newest %d", len(lines), lines[0], lines[len(lines)-1], kind.limit)
			}
			if text := book.text(); text != strings.Join(book.take(), "\n") {
				t.Errorf("the text for the clipboard is not what the view shows")
			}
		})
	}
}

func TestBusySingBoxDoesNotPushGoSingsOwnLinesOut(t *testing.T) {
	var book logBook
	book.add("[12:00:00] Starting VPN connection...", false)
	book.add("[sing-box LOG] the first line", true)
	book.add("[12:00:01] VPN connection established", false)
	for i := 0; i < 10*maxSingBoxLines; i++ {
		book.add(fmt.Sprint("[sing-box LOG] chatter ", i), true)
	}
	book.add("[12:30:00] VPN connection lost: sing-box exited with code 1", false)
	book.add("[sing-box LOG] the last line", true)

	lines := book.take()
	want := []string{"[12:00:00] Starting VPN connection...", "[12:00:01] VPN connection established", leftOutNote}
	for i, line := range want {
		if lines[i] != line {
			t.Fatalf("line %d of the view is %q, want %q", i, lines[i], line)
		}
	}
	if end := lines[len(lines)-3:]; end[0] != fmt.Sprint("[sing-box LOG] chatter ", 10*maxSingBoxLines-1) ||
		end[1] != "[12:30:00] VPN connection lost: sing-box exited with code 1" || end[2] != "[sing-box LOG] the last line" {
		t.Errorf("the view ends with %q, want the lines in the order they came", end)
	}
	if len(lines) != 3+1+maxSingBoxLines {
		t.Errorf("the view has %d lines, want go-sing's three, the note and sing-box's newest %d", len(lines), maxSingBoxLines)
	}
	if strings.Count(strings.Join(lines, "\n"), leftOutNote) != 1 {
		t.Errorf("the note about the earlier lines appears more than once")
	}
}

func TestNoteAboutLinesLeftOutNamesTheLogOfAnInstalledGoSing(t *testing.T) {
	// A go-sing without an installer names the file in the folder beside its program, as before.
	if leftOutNoteFor(`logs\sing-box.log`) != leftOutNote {
		t.Errorf("the note reads %q, want %q", leftOutNoteFor(`logs\sing-box.log`), leftOutNote)
	}
	installed := `C:\ProgramData\go-sing\logs\sing-box.log`
	book := logBook{note: leftOutNoteFor(installed)}
	for i := 0; i < maxSingBoxLines+1; i++ {
		book.add(fmt.Sprint("[sing-box LOG] ", i), true)
	}
	if lines := book.take(); lines[0] != "[earlier lines of sing-box are in "+installed+"]" {
		t.Errorf("the view begins with %q, want the note with the file's whole name", lines[0])
	}
}

func TestQuietLogHasNoNoteAboutLinesLeftOut(t *testing.T) {
	var book logBook
	book.add("[12:00:00] Starting VPN connection...", false)
	for i := 0; i < maxSingBoxLines; i++ {
		book.add(fmt.Sprint("[sing-box LOG] ", i), true)
	}
	if lines := book.take(); len(lines) != maxSingBoxLines+1 || strings.Contains(strings.Join(lines, "\n"), leftOutNote) {
		t.Errorf("%d lines are shown for %d that were added, or the note about lines left out is among them", len(lines), maxSingBoxLines+1)
	}
	book.add("[sing-box LOG] one more than fits", true)
	if lines := book.take(); len(lines) != maxSingBoxLines+2 || lines[1] != leftOutNote {
		t.Errorf("with one line too many the view has %d lines and its second is %q, want the note there", len(lines), lines[1])
	}
	// The book drops its oldest lines at twice the limit, and holds exactly the limit right after.
	for len(book.singBox) != maxSingBoxLines {
		book.add("[sing-box LOG] more", true)
	}
	if lines := book.take(); len(lines) != maxSingBoxLines+2 || lines[1] != leftOutNote {
		t.Errorf("right after the book dropped lines, the view has %d lines and its second is %q, want the note there", len(lines), lines[1])
	}
}

func TestLogBookAsksForOneRedrawAtATime(t *testing.T) {
	var book logBook
	if book.add("first", false) != logRefreshDelay {
		t.Errorf("the first line did not ask for a redraw")
	}
	if book.add("second", true) != 0 {
		t.Errorf("a second redraw was asked for while one was on its way")
	}
	if book.text(); book.add("third", false) != 0 {
		t.Errorf("reading the text for the clipboard counted as a redraw")
	}
	if book.take(); book.add("fourth", true) != logRefreshDelay {
		t.Errorf("after a redraw, a new line did not ask for the next one")
	}
}

func TestLogBookSlowsDownWhenRedrawsAreCostly(t *testing.T) {
	var book logBook
	book.redrawTook(300 * time.Millisecond)
	if delay := book.add("a line", false); delay != 900*time.Millisecond {
		t.Errorf("after a redraw of 300ms the next one is asked for in %v, want three times as long", delay)
	}
	book.take()
	book.redrawTook(time.Minute)
	if delay := book.add("a line", false); delay != maxRefreshDelay {
		t.Errorf("the wait for a redraw is %v, want it capped at %v", delay, maxRefreshDelay)
	}
}

func TestLogBookCutsLongLinesBetweenCharacters(t *testing.T) {
	// With one byte in front, the limit falls in the middle of a two-byte character.
	var book logBook
	book.add("a"+strings.Repeat("я", maxLineLength), true)
	line := book.text()
	if !utf8.ValidString(line) || !strings.HasSuffix(line, "я ...") || len(line) != maxLineLength-1+4 {
		t.Errorf("a long line became %d bytes, valid=%v, ending %q", len(line), utf8.ValidString(line), line[len(line)-8:])
	}
}

func TestLogViewFollowsItsEnd(t *testing.T) {
	test.NewApp()
	a := &App{}
	a.logsText = newLineView()
	a.logsScroll = a.logsText.scroll
	window := test.NewWindow(a.logsScroll)
	defer window.Close()
	window.Resize(fyne.NewSize(400, 300))

	// What the window's canvas does in the frame after a refresh: it lays the scroll out again when the smallest size
	// of its content has changed, which the test's canvas does not do by itself.
	frame := func() { test.WidgetRenderer(a.logsScroll).Layout(a.logsScroll.Size()) }
	end := func() float32 { return max(0, a.logsScroll.Content.MinSize().Height-a.logsScroll.Size().Height) }
	n := 0
	add := func(count int) {
		for i := 0; i < count; i++ {
			n++
			a.logs.add(fmt.Sprintf("[12:00:%02d] line %d", n%60, n), false)
		}
		a.drawLogs()
		frame()
	}

	add(5)
	for _, more := range []int{40, 10, 10} {
		add(more)
		if a.logsScroll.Offset.Y < end()-1 {
			t.Fatalf("with %d lines the view shows them from %v down, and its end from %v down", n, a.logsScroll.Offset.Y, end())
		}
	}

	// A view that the user has scrolled up stays where it is.
	a.logsScroll.ScrollToTop()
	frame()
	add(10)
	if a.logsScroll.Offset.Y != 0 {
		t.Errorf("a view that was scrolled to its top moved to %v when lines came", a.logsScroll.Offset.Y)
	}
}

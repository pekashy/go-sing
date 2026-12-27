package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func TestLogBookKeepsTheNewestLines(t *testing.T) {
	var book logBook
	for i := 0; i < 5*maxLogLines; i++ {
		book.add(fmt.Sprint("line ", i))
		if len(book.lines) > 2*maxLogLines {
			t.Fatalf("the book holds %d lines", len(book.lines))
		}
	}
	lines := book.take()
	if len(lines) != maxLogLines || lines[0] != fmt.Sprint("line ", 4*maxLogLines) || lines[len(lines)-1] != fmt.Sprint("line ", 5*maxLogLines-1) {
		t.Errorf("the view gets %d lines, from %q to %q; want the newest %d", len(lines), lines[0], lines[len(lines)-1], maxLogLines)
	}
	if text := book.text(); text != strings.Join(lines, "\n") {
		t.Errorf("the text for the clipboard is not what the view shows")
	}
}

func TestLogBookAsksForOneRedrawAtATime(t *testing.T) {
	var book logBook
	if book.add("first") != logRefreshDelay {
		t.Errorf("the first line did not ask for a redraw")
	}
	if book.add("second") != 0 {
		t.Errorf("a second redraw was asked for while one was on its way")
	}
	if book.text(); book.add("third") != 0 {
		t.Errorf("reading the text for the clipboard counted as a redraw")
	}
	if book.take(); book.add("fourth") != logRefreshDelay {
		t.Errorf("after a redraw, a new line did not ask for the next one")
	}
}

func TestLogBookSlowsDownWhenRedrawsAreCostly(t *testing.T) {
	var book logBook
	book.redrawTook(300 * time.Millisecond)
	if delay := book.add("a line"); delay != 900*time.Millisecond {
		t.Errorf("after a redraw of 300ms the next one is asked for in %v, want three times as long", delay)
	}
	book.take()
	book.redrawTook(time.Minute)
	if delay := book.add("a line"); delay != maxRefreshDelay {
		t.Errorf("the wait for a redraw is %v, want it capped at %v", delay, maxRefreshDelay)
	}
}

func TestLogBookCutsLongLinesBetweenCharacters(t *testing.T) {
	var book logBook
	book.add(strings.Repeat("я", maxLineLength))
	line := book.text()
	if !utf8.ValidString(line) || !strings.HasSuffix(line, " ...") || len(line) > maxLineLength+4 {
		t.Errorf("a long line became %d bytes, valid=%v, ending %q", len(line), utf8.ValidString(line), line[len(line)-8:])
	}
}

// TestLinesLookLikeOneCodeBlock holds setLines to its promise, which rests on how
// the toolkit lays out text and could change with a new version of it.
func TestLinesLookLikeOneCodeBlock(t *testing.T) {
	test.NewApp()
	lines := []string{
		"[18:02:00] Starting VPN connection...",
		"[sing-box LOG] +0000 2026-12-27 15:04:05 INFO [1000001 0ms] inbound/tun[tun-in]: inbound connection from 172.19.0.1:40001",
		"",
		"[sing-box LOG] awordthatistoolongforthewidthofthewindowandhastobebrokensomewhereinthemiddle и кириллица",
		"{",
		"  \"log\": {\"level\": \"info\"}",
		"}",
	}
	render := func(fill func(view *widget.RichText)) (*widget.RichText, fyne.Canvas) {
		view := widget.NewRichText()
		view.Wrapping = fyne.TextWrapWord
		window := test.NewWindow(container.NewScroll(view))
		window.Resize(fyne.NewSize(400, 500))
		fill(view)
		return view, window.Canvas()
	}
	block, blockCanvas := render(func(view *widget.RichText) {
		view.Segments = []widget.RichTextSegment{&widget.TextSegment{Style: widget.RichTextStyleCodeBlock, Text: strings.Join(lines, "\n")}}
		view.Refresh()
	})
	lined, linedCanvas := render(func(view *widget.RichText) { setLines(view, lines) })

	if lined.String() != block.String() {
		t.Errorf("the text reads %q, want %q", lined.String(), block.String())
	}
	want, got := blockCanvas.Capture(), linedCanvas.Capture()
	differing := 0
	for y := want.Bounds().Min.Y; y < want.Bounds().Max.Y; y++ {
		for x := want.Bounds().Min.X; x < want.Bounds().Max.X; x++ {
			if want.At(x, y) != got.At(x, y) {
				differing++
			}
		}
	}
	if differing > 0 {
		t.Errorf("%d pixels differ between the lines and one code block", differing)
	}
}

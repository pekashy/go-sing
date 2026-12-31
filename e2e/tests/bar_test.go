//go:build windows

package e2e

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// screenBar is a strip along the top of the screen in a recorded run: a film shows neither what a test does through go-sing's test hook nor which processes there are.
type screenBar struct {
	window, canvas uintptr
	room           int32

	mutex sync.Mutex
	// wanted is the text that the strip's thread is to show next.
	wanted    string
	step      string
	processes []*barProcess
	endings   int
}

type barProcess struct {
	Process
	handle windows.Handle
	ended  bool
	// 1 for the process that ended first.
	endedAs int
	code    string
}

var bar *screenBar

const (
	barLeft   = 96
	barHeight = 24
)

func startBar() (*screenBar, error) {
	b := &screenBar{step: "the tests begin"}
	shown := make(chan error)
	go b.show(shown)
	return b, <-shown
}

func (b *screenBar) show(shown chan<- error) {
	// A window gets its messages on the thread that made it.
	runtime.LockOSThread()
	class, _ := windows.UTF16PtrFromString("STATIC")
	face, _ := windows.UTF16PtrFromString("Segoe UI Semibold")
	width, _, _ := procGetSystemMetrics.Call(smCxScreen)
	window, _, err := procCreateWindowExW.Call(wsExTopmost|wsExToolWindow|wsExNoActivate, uintptr(unsafe.Pointer(class)), 0,
		wsPopup|wsVisible|wsBorder|ssLeftNoWordWrap|ssCenterImage|ssNoPrefix, barLeft, 0, width-barLeft, barHeight, 0, 0, 0, 0)
	if window == 0 {
		shown <- fmt.Errorf("the strip on the screen: %w", err)
		return
	}
	font, _, _ := procCreateFontW.Call(^uintptr(11), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 0, 0, uintptr(unsafe.Pointer(face)))
	procSendMessageW.Call(window, wmSetFont, font, 1)
	b.window, b.room = window, int32(width)-barLeft-12
	// The strip's own typeface in a canvas of its own measures what fits.
	b.canvas, _, _ = procCreateCompatibleDC.Call(0)
	procSelectObject.Call(b.canvas, font)
	shown <- nil

	go func() {
		// A sing-box that only reports its version, or a VPN that is stopped at once, is there for a fraction of a second.
		for range time.Tick(25 * time.Millisecond) {
			b.refresh()
		}
	}()
	var message struct {
		window  uintptr
		id      uint32
		wParam  uintptr
		lParam  uintptr
		time    uint32
		x, y    int32
		private uint32
	}
	for {
		if got, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0); int32(got) <= 0 {
			return
		}
		if message.id == wmShowText {
			b.showText()
			continue
		}
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&message)))
	}
}

// wmShowText asks the strip's thread to show the text that is wanted.
const wmShowText = wmApp + 1

// showText runs on the strip's thread, where setting the text of its window calls the window at once.
func (b *screenBar) showText() {
	b.mutex.Lock()
	text := b.wanted
	b.mutex.Unlock()
	line, _ := windows.UTF16PtrFromString(text)
	procSetWindowTextW.Call(b.window, uintptr(unsafe.Pointer(line)))
}

// refresh is also called before a picture of the screen is taken, so that the picture never shows a process that has ended as running.
func (b *screenBar) refresh() {
	if b == nil {
		return
	}
	b.mutex.Lock()
	// Two lists of processes that were applied out of their order would show a process that has just started as ended.
	if processes, err := processEntries(); err == nil {
		b.update(processes)
	}
	b.mutex.Unlock()
	b.paint()
}

// paint leaves the text to the strip's own thread: setting the text of another thread's window waits until that
// thread answers, and the guard against a test that is stuck must not wait for anything.
func (b *screenBar) paint() {
	b.mutex.Lock()
	text := b.text()
	changed := text != b.wanted
	b.wanted = text
	b.mutex.Unlock()
	if changed {
		procPostMessageW.Call(b.window, wmShowText, 0, 0)
	}
}

func (b *screenBar) fits(text string) bool {
	line, _ := windows.UTF16FromString(text)
	var size struct{ width, height int32 }
	procGetTextExtentPoint32W.Call(b.canvas, uintptr(unsafe.Pointer(&line[0])), uintptr(len(line)-1), uintptr(unsafe.Pointer(&size)))
	return size.width <= b.room
}

func (b *screenBar) update(processes []Process) {
	running := map[uint32]bool{}
	for _, process := range processes {
		if name := strings.ToLower(process.Name); name != goSingExe && name != singBoxExe {
			continue
		}
		running[process.PID] = true
		if b.find(process.PID) == nil {
			// Only a handle that was opened while the process ran gives its exit code later.
			handle, _ := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, process.PID)
			process.Path, process.Elevated, process.User = processDetails(process.PID)
			// This program has no administrator rights, and Windows lets such a program look into a process only if that has none either.
			if probe, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, process.PID); err == nil {
				windows.CloseHandle(probe)
			} else if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				process.Elevated = true
			}
			b.processes = append(b.processes, &barProcess{Process: process, handle: handle})
		}
	}
	for _, process := range b.processes {
		if !process.ended && !running[process.PID] {
			b.endings++
			process.end(b.endings)
		}
	}
}

func (p *barProcess) end(endedAs int) {
	p.ended, p.endedAs = true, endedAs
	var code uint32
	if p.handle != 0 && windows.GetExitCodeProcess(p.handle, &code) == nil {
		p.code = fmt.Sprintf(" (%d)", code)
	}
	windows.CloseHandle(p.handle)
	p.handle = 0
}

func (p *barProcess) String() string {
	text := fmt.Sprintf("%s %d", p.Name, p.PID)
	if p.Elevated {
		text += " admin"
	}
	if folder := filepath.Base(filepath.Dir(p.Path)); strings.EqualFold(p.Name, singBoxExe) && p.Path != "" && !strings.EqualFold(folder, dataDirName) {
		text += ", in " + folder
	}
	if p.ended {
		text += ", ended" + p.code
	}
	return text
}

func (b *screenBar) text() string {
	head := fmt.Sprintf(" %s  test: %s  |  ", time.Now().Format("15:04:05"), b.step)
	if len(b.processes) == 0 {
		return head + "no go-sing.exe, no sing-box.exe"
	}
	// The processes that have ended make room, the one that ended first before the others.
	for hidden := 0; ; hidden++ {
		var each []string
		more := false
		for _, process := range b.processes {
			if !process.ended || process.endedAs > hidden {
				each = append(each, process.String())
				more = more || process.ended
			} else if len(each) == 0 || each[len(each)-1] != "…" {
				each = append(each, "…")
			}
		}
		if text := head + strings.Join(each, " · "); !more || b.fits(text) {
			return text
		}
	}
}

func (b *screenBar) find(pid uint32) *barProcess {
	for _, process := range b.processes {
		if process.PID == pid && !process.ended {
			return process
		}
	}
	return nil
}

func (b *screenBar) say(format string, args ...any) {
	if b == nil {
		return
	}
	step := fmt.Sprintf(format, args...)
	if runes := []rune(step); len(runes) > 70 {
		step = string(runes[:70]) + "…"
	}
	b.mutex.Lock()
	b.step = step
	b.mutex.Unlock()
	b.paint()
}

func (b *screenBar) newScenario() {
	b.mutex.Lock()
	for _, process := range b.processes {
		windows.CloseHandle(process.handle)
	}
	b.processes, b.endings, b.step = nil, 0, "the test begins"
	b.mutex.Unlock()
	b.paint()
}

func (b *screenBar) nameOf(pid uint32) string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	if process := b.find(pid); process != nil {
		return fmt.Sprintf("%s %d", process.Name, pid)
	}
	return fmt.Sprintf("process %d", pid)
}

func windowName(handle uintptr) string {
	window := describeWindow(windows.HWND(handle))
	switch {
	case window.Title != "":
		return fmt.Sprintf("the window %q", window.Title)
	case window.Class != "":
		return "a window of class " + window.Class
	}
	return "a window that is gone"
}

type narrated struct {
	Sys
	as string
}

func (n narrated) Spawn(request SpawnRequest) (uint32, error) {
	bar.say("start %s%s", filepath.Base(request.Exe), n.as)
	return n.Sys.Spawn(request)
}

func (n narrated) Kill(pid uint32) error {
	bar.say("end %s by force", bar.nameOf(pid))
	return n.Sys.Kill(pid)
}

func (n narrated) CloseWindow(handle uintptr) error {
	bar.say("ask %s to close", windowName(handle))
	return n.Sys.CloseWindow(handle)
}

func (n narrated) MinimizeWindow(handle uintptr) error {
	bar.say("minimise %s", windowName(handle))
	return n.Sys.MinimizeWindow(handle)
}

func (n narrated) Click(handle uintptr, x, y int32) error {
	bar.say("click the mouse at %d, %d", x, y)
	return n.Sys.Click(handle, x, y)
}

func (n narrated) SetConsentPrompt(prompt bool) error {
	bar.say("switch Windows' elevation prompt %s", map[bool]string{true: "on", false: "off"}[prompt])
	return n.Sys.SetConsentPrompt(prompt)
}

func (n narrated) Run(exe string, args ...string) (string, error) {
	bar.say("run %s %s", exe, strings.Join(args, " "))
	return n.Sys.Run(exe, args...)
}

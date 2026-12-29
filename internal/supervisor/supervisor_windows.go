//go:build windows

package supervisor

import (
	"bufio"
	"errors"
	"fmt"
	"go-sing/config"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// gracePeriod is how long sing-box gets to shut down by itself.
const gracePeriod = 5 * time.Second

// Main takes the address that go-sing listens on and the token that tells go-sing who is calling, and returns the exit code.
func Main(args []string) int {
	if len(args) != 2 {
		return 2
	}
	conn, err := dialApp(args[0])
	if err != nil {
		return 2
	}
	defer conn.Close()

	// The interrupt that is meant for sing-box must not end this process as well.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)

	app := &link{conn: conn, reader: bufio.NewReader(conn), writer: bufio.NewWriter(conn)}
	if app.send(MsgHello, args[1]) != nil || !awaitWelcome(conn, app.reader, usualTimeouts.welcome) {
		return 2
	}
	return supervise(app)
}

// dialApp refuses every address but this machine's own: the process has
// administrator rights and takes commands from whoever is on the other end.
func dialApp(address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("%s is not an address of this machine", address)
	}
	return net.DialTimeout("tcp", address, 10*time.Second)
}

type link struct {
	conn   net.Conn
	reader *bufio.Reader
	mu     sync.Mutex
	writer *bufio.Writer
}

func (l *link) send(kind, payload string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.writer.WriteString(Encode(kind, payload))
	return l.writer.Flush()
}

func (l *link) forward(lines *outbox) {
	for {
		batch, skipped, more := lines.take()
		if !more {
			return
		}
		l.mu.Lock()
		if skipped > 0 {
			l.writer.WriteString(Encode(MsgLog, fmt.Sprintf(
				"[%d lines are left out here; the file %s\\%s has them all]", skipped, config.SingBoxLogDir, config.SingBoxLogFile)))
		}
		for _, line := range batch {
			l.writer.WriteString(Encode(MsgLog, line))
		}
		l.writer.Flush()
		l.mu.Unlock()
	}
}

// stopRequested is closed when go-sing sends "stop", and when go-sing is gone.
func (l *link) stopRequested() <-chan struct{} {
	stop := make(chan struct{})
	go func() {
		defer close(stop)
		for {
			line, err := l.reader.ReadString('\n')
			if err != nil {
				return
			}
			if kind, _ := Decode(line); kind == MsgStop {
				return
			}
		}
	}()
	return stop
}

func supervise(app *link) int {
	exe, err := os.Executable()
	if err != nil {
		app.send(MsgError, err.Error())
		return 1
	}
	appDir := filepath.Dir(exe)
	dataDir := filepath.Join(appDir, config.GoSingDataDir)
	singBox := filepath.Join(dataDir, config.SingBoxExeName)
	stop := app.stopRequested()

	ended := endStrays(singBox)

	logs, err := openLogFileWhenFree(filepath.Join(dataDir, config.SingBoxLogDir, config.SingBoxLogFile))
	if err != nil {
		app.send(MsgError, "cannot write sing-box's log file: "+err.Error())
		return 1
	}
	defer logs.Close()
	for _, stray := range ended {
		text := fmt.Sprintf("[A sing-box that an earlier go-sing started was still running, and has been ended: %s (pid %d)]", stray.Path, stray.PID)
		logs.WriteLine(text)
		app.send(MsgLog, text)
	}
	logs.Flush()

	select {
	case <-stop:
		return 0
	default:
	}

	lines := newOutbox()
	forwarded := make(chan struct{})
	go func() {
		defer close(forwarded)
		app.forward(lines)
	}()
	note := func(text string) {
		logs.WriteLine(text)
		lines.add(text)
	}
	finish := func(kind, payload string) {
		// From here on nothing may wait for a go-sing that is no longer reading.
		app.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		lines.close()
		waitBriefly(forwarded)
		app.send(kind, payload)
	}

	configPath := filepath.Join(dataDir, config.SingBoxConfigFile)
	pacing := restarts{began: time.Now()}
	for {
		startedAt := time.Now()
		sing, err := startSingBox(singBox, configPath, appDir)
		if err != nil {
			finish(MsgError, err.Error())
			return 1
		}
		app.send(MsgStarted, strconv.Itoa(sing.pid))
		if sing.untied != nil {
			note(fmt.Sprintf("[Windows did not tie sing-box to go-sing (%v): if go-sing is ended by force, sing-box may stay]", sing.untied))
		}
		said := &sayings{}
		copied := make(chan struct{})
		go func() {
			defer close(copied)
			copyOutput(sing.output, logs, lines, said.hear)
		}()

		stopped := awaitEnd(sing, stop, note)
		waitBriefly(copied)
		if stopped || !said.refusedBeforeUp() {
			finish(MsgExited, strconv.Itoa(sing.code))
			return 0
		}
		pause, again := pacing.next(time.Now(), time.Since(startedAt))
		if !again {
			finish(MsgExited, strconv.Itoa(sing.code))
			return 0
		}
		note(fmt.Sprintf("[sing-box could not make its network device, which Windows may still be taking away from an earlier sing-box; it starts again in %v]", pause))
		logs.Flush()
		app.send(MsgRestarting, "")
		if !rest(stop, pause) {
			finish(MsgExited, strconv.Itoa(sing.code))
			return 0
		}
	}
}

// awaitEnd waits until sing-box ends, by itself or at go-sing's request, and tells whether go-sing asked. A sing-box
// that is ended by force may leave its network settings behind, so the log says when that happened.
func awaitEnd(sing *child, stop <-chan struct{}, note func(string)) bool {
	select {
	case <-sing.exited:
		return false
	case <-stop:
	}
	if err := sing.interrupt(); err != nil {
		select {
		// A sing-box that is ending by itself just now cannot be asked either.
		case <-sing.exited:
		case <-time.After(time.Second):
			note(fmt.Sprintf("[sing-box could not be asked to shut down (%v) and was ended]", err))
			sing.kill()
		}
	}
	select {
	case <-sing.exited:
	case <-time.After(gracePeriod):
		note(fmt.Sprintf("[sing-box did not shut down within %v and was ended]", gracePeriod))
		sing.kill()
		<-sing.exited
	}
	return true
}

// logFileWait covers the cmd.exe in which go-sing 1.1 started sing-box, which holds the log file until it notices
// that its sing-box has ended.
var logFileWait = 5 * time.Second

func openLogFileWhenFree(path string) (*logFile, error) {
	deadline := time.Now().Add(logFileWait)
	for {
		logs, err := openLogFile(path)
		if err == nil || !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || time.Now().After(deadline) {
			return logs, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func waitBriefly(done <-chan struct{}) {
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func copyOutput(output *os.File, logs *logFile, lines *outbox, hear func(string)) {
	defer output.Close()
	defer logs.Flush()
	reader := bufio.NewReaderSize(output, 64<<10)
	for {
		// A line that does not fit the buffer arrives in pieces, each one a line of its own.
		chunk, err := reader.ReadSlice('\n')
		if line := CleanLine(strings.TrimRight(string(chunk), "\r\n")); line != "" {
			logs.WriteLine(line)
			lines.add(line)
			hear(line)
		}
		if err != nil && err != bufio.ErrBufferFull {
			return
		}
		if reader.Buffered() == 0 {
			logs.Flush()
		}
	}
}

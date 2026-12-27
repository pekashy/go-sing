//go:build windows

package supervisor

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"go-sing/internal/elevation"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	// reportTimeout is how long a supervisor that was started gets to report in.
	reportTimeout = 30 * time.Second
	helloTimeout  = 10 * time.Second
)

// Session is one run of sing-box under a supervisor, seen from go-sing.
type Session struct {
	conn      net.Conn
	events    chan Event
	closed    chan struct{}
	closeOnce sync.Once
}

// Launch starts a supervisor and waits until it has reported in, which for a
// go-sing without administrator rights lasts as long as the user takes to answer Windows' prompt.
func Launch(ctx context.Context) (*Session, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return launch(ctx, exe)
}

func launch(ctx context.Context, exe string) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(secret)

	gone, err := startSupervisor(exe, listener.Addr().String(), token)
	if err != nil {
		return nil, err
	}

	type accepted struct {
		conn net.Conn
		err  error
	}
	arrival := make(chan accepted, 1)
	go func() {
		conn, err := acceptSupervisor(listener, token)
		arrival <- accepted{conn, err}
	}()

	// A supervisor that reports in after this function has given up would run
	// sing-box with nobody to stop it; closing its connection makes it stop.
	turnAway := func() {
		go func() {
			if late := <-arrival; late.conn != nil {
				late.conn.Close()
			}
		}()
	}

	take := func(result accepted) (*Session, error) {
		if result.err != nil {
			return nil, result.err
		}
		session := &Session{conn: result.conn, events: make(chan Event, 256), closed: make(chan struct{})}
		go session.read()
		return session, nil
	}

	select {
	case result := <-arrival:
		return take(result)
	case <-gone:
		// One that reported in and ended right away has left its reason in the connection.
		select {
		case result := <-arrival:
			return take(result)
		case <-time.After(2 * time.Second):
			turnAway()
			return nil, errors.New("the process that should run sing-box ended at once")
		}
	case <-ctx.Done():
		turnAway()
		return nil, ctx.Err()
	}
}

// startSupervisor returns a channel that is closed when the supervisor's process ends.
func startSupervisor(exe, address, token string) (<-chan struct{}, error) {
	gone := make(chan struct{})
	if elevation.IsElevated() {
		cmd := exec.Command(exe, Command, address, token)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		go func() {
			cmd.Wait()
			close(gone)
		}()
		return gone, nil
	}

	process, err := elevation.StartElevated(exe, Command+" "+address+" "+token)
	if err != nil {
		return nil, err
	}
	go func() {
		windows.WaitForSingleObject(process, windows.INFINITE)
		windows.CloseHandle(process)
		close(gone)
	}()
	return gone, nil
}

// acceptSupervisor waits for the connection that knows the token; anything else
// that finds the port is turned away.
func acceptSupervisor(listener net.Listener, token string) (net.Conn, error) {
	deadline := time.Now().Add(reportTimeout)
	listener.(*net.TCPListener).SetDeadline(deadline)
	for {
		conn, err := listener.Accept()
		if err != nil {
			return nil, fmt.Errorf("the process that should run sing-box did not report in: %w", err)
		}
		conn.SetReadDeadline(time.Now().Add(helloTimeout))
		line, err := readHello(conn)
		kind, payload := Decode(line)
		if err == nil && kind == MsgHello && subtle.ConstantTimeCompare([]byte(payload), []byte(token)) == 1 {
			conn.SetReadDeadline(time.Time{})
			return conn, nil
		}
		conn.Close()
	}
}

// readHello reads the first line byte by byte: a buffered reader would take
// part of what follows the line away from the session's reader.
func readHello(conn net.Conn) (string, error) {
	var line []byte
	next := make([]byte, 1)
	for len(line) < 128 {
		if _, err := io.ReadFull(conn, next); err != nil {
			return "", err
		}
		if next[0] == '\n' {
			return string(line), nil
		}
		line = append(line, next[0])
	}
	return "", errors.New("the first line is too long")
}

func (s *Session) read() {
	defer close(s.events)
	reader := bufio.NewReaderSize(s.conn, 64<<10)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			s.deliver(Event{Kind: EventLost})
			return
		}
		kind, text := Decode(line)
		if !s.deliver(Event{Kind: kind, Text: text}) || kind == MsgExited || kind == MsgError {
			return
		}
	}
}

func (s *Session) deliver(event Event) bool {
	select {
	case s.events <- event:
		return true
	case <-s.closed:
		return false
	}
}

// Events delivers the supervisor's messages and is closed after the last one,
// which is MsgExited, MsgError or EventLost.
func (s *Session) Events() <-chan Event {
	return s.events
}

// Stop asks the supervisor to end sing-box; MsgExited follows.
func (s *Session) Stop() {
	s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	s.conn.Write([]byte(Encode(MsgStop, "")))
}

// Close ends the session, which makes a supervisor that still runs sing-box end it.
func (s *Session) Close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.conn.Close()
	})
}

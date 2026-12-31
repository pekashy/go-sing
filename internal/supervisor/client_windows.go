//go:build windows

package supervisor

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"go-sing/internal/elevation"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

type Session struct {
	conn      net.Conn
	events    chan Event
	closed    chan struct{}
	closeOnce sync.Once
}

// Launch returns once the supervisor has reported in, which for a go-sing without administrator rights is when the user has answered Windows' prompt.
// The handover is nil from a go-sing that was not installed, whose supervisor finds the config beside the program.
func Launch(ctx context.Context, handover *Handover) (*Session, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return launch(ctx, exe, handover)
}

func launch(ctx context.Context, exe string, handover *Handover) (*Session, error) {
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

	type start struct {
		gone <-chan struct{}
		err  error
	}
	starting := make(chan start, 1)
	go func() {
		gone, err := startSupervisor(exe, listener.Addr().String(), token)
		starting <- start{gone, err}
	}()
	var gone <-chan struct{}
	select {
	case started := <-starting:
		if started.err != nil {
			return nil, started.err
		}
		gone = started.gone
	case <-ctx.Done():
		// Windows' prompt may stay open; a supervisor that it lets through later finds nobody listening and ends.
		return nil, ctx.Err()
	}

	type accepted struct {
		conn net.Conn
		err  error
	}
	arrival := make(chan accepted, 1)
	go func() {
		conn, err := acceptSupervisor(listener.(*net.TCPListener), token, usualTimeouts)
		arrival <- accepted{conn, err}
	}()

	// A supervisor that reports in too late is not welcomed, so it starts no sing-box.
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
		if err := welcome(result.conn, handover); err != nil {
			result.conn.Close()
			return nil, err
		}
		session := &Session{conn: result.conn, events: make(chan Event, 256), closed: make(chan struct{})}
		go session.read()
		return session, nil
	}

	select {
	case result := <-arrival:
		return take(result)
	case <-gone:
		turnAway()
		return nil, errors.New("the process that should run sing-box ended at once")
	case <-ctx.Done():
		turnAway()
		return nil, ctx.Err()
	}
}

// startSupervisor is a variable so that a test can play Windows' prompt; its channel is closed when the supervisor's process ends.
var startSupervisor = func(exe, address, token string) (<-chan struct{}, error) {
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

// Events is closed after the last message, which is MsgExited, MsgError or EventLost.
func (s *Session) Events() <-chan Event {
	return s.events
}

// Stop is answered with MsgExited.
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

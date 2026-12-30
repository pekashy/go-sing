package supervisor

import (
	"bufio"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

type timeouts struct {
	report, hello, welcome time.Duration
}

var usualTimeouts = timeouts{report: 30 * time.Second, hello: 10 * time.Second, welcome: 30 * time.Second}

func acceptSupervisor(listener *net.TCPListener, token string, wait timeouts) (net.Conn, error) {
	listener.SetDeadline(time.Now().Add(wait.report))
	found := make(chan net.Conn)
	over := make(chan struct{})
	defer close(over)
	failed := make(chan error, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				failed <- err
				return
			}
			// Each caller is heard on its own, so that one who says nothing holds the supervisor up no longer.
			go func() {
				if !knowsToken(conn, token, wait.hello) {
					conn.Close()
					return
				}
				select {
				case found <- conn:
				case <-over:
					conn.Close()
				}
			}()
		}
	}()

	select {
	case conn := <-found:
		return conn, nil
	case err := <-failed:
		return nil, fmt.Errorf("the process that should run sing-box did not report in: %w", err)
	}
}

func knowsToken(conn net.Conn, token string, timeout time.Duration) bool {
	conn.SetReadDeadline(time.Now().Add(timeout))
	defer conn.SetReadDeadline(time.Time{})
	line, err := readHello(conn)
	kind, payload := Decode(line)
	return err == nil && kind == MsgHello && subtle.ConstantTimeCompare([]byte(payload), []byte(token)) == 1
}

// readHello takes no byte beyond the line, because what follows belongs to the session's reader.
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

// welcome lets the supervisor start sing-box, which it must not do for a go-sing that has stopped waiting.
func welcome(conn net.Conn, handover *Handover) error {
	conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	defer conn.SetWriteDeadline(time.Time{})
	_, err := conn.Write([]byte(Encode(MsgWelcome, handover.encode())))
	return err
}

// awaitWelcome returns what came with the welcome, which is empty from a go-sing that was not installed.
func awaitWelcome(conn net.Conn, reader *bufio.Reader, timeout time.Duration) (payload string, welcomed bool) {
	conn.SetReadDeadline(time.Now().Add(timeout))
	defer conn.SetReadDeadline(time.Time{})
	line, err := readLine(reader, maxWelcome)
	kind, payload := Decode(line)
	return payload, err == nil && kind == MsgWelcome
}

// readLine gives up on a line that is longer than the limit, so that nobody can make this process keep whatever
// they send.
func readLine(reader *bufio.Reader, limit int) (string, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		line = append(line, part...)
		switch {
		case err == nil:
			return string(line), nil
		case err != bufio.ErrBufferFull:
			return "", err
		case len(line) > limit:
			return "", errors.New("the line is too long")
		}
	}
}

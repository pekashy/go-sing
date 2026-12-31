package supervisor

import (
	"bufio"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

type accepted struct {
	conn net.Conn
	err  error
}

func listen(t *testing.T, token string, wait timeouts) (dial func() net.Conn, result <-chan accepted) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	results := make(chan accepted, 1)
	go func() {
		conn, err := acceptSupervisor(listener.(*net.TCPListener), token, wait)
		results <- accepted{conn, err}
	}()
	return func() net.Conn {
		conn, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}, results
}

func TestCallerWhoSaysNothingHoldsNobodyUp(t *testing.T) {
	dial, result := listen(t, "the-token", usualTimeouts)
	dial()
	dial().Write([]byte("hello half a li"))
	supervisor := dial()
	supervisor.Write([]byte(Encode(MsgHello, "the-token") + Encode(MsgLog, "what follows")))

	select {
	case got := <-result:
		if got.err != nil {
			t.Fatal(got.err)
		}
		defer got.conn.Close()
		if got.conn.RemoteAddr().String() != supervisor.LocalAddr().String() {
			t.Errorf("a caller was accepted that is not the one with the token")
		}
		got.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if line, err := bufio.NewReader(got.conn).ReadString('\n'); err != nil || line != Encode(MsgLog, "what follows") {
			t.Errorf("after the hello the connection holds %q (%v), want the line that the caller sent next", line, err)
		}
	case <-time.After(usualTimeouts.hello / 2):
		t.Fatalf("the caller with the token was kept waiting behind callers who say nothing")
	}
}

func TestCallerWithoutTheTokenIsTurnedAway(t *testing.T) {
	short := timeouts{report: 300 * time.Millisecond, hello: 200 * time.Millisecond}
	for name, hello := range map[string]string{
		"a wrong token":     Encode(MsgHello, "another-token"),
		"a part of it":      Encode(MsgHello, "the-tok"),
		"more than it":      Encode(MsgHello, "the-token-and-more"),
		"no hello":          Encode(MsgLog, "the-token"),
		"half a line":       "hello the-tok",
		"nothing, for long": "",
	} {
		t.Run(name, func(t *testing.T) {
			dial, result := listen(t, "the-token", short)
			caller := dial()
			caller.Write([]byte(hello))
			caller.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := caller.Read(make([]byte, 1)); err == nil {
				t.Errorf("the caller got an answer")
			} else if errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("the caller was not hung up on")
			}
			select {
			case got := <-result:
				if got.err == nil {
					got.conn.Close()
					t.Fatalf("the caller was accepted")
				}
				if !strings.Contains(got.err.Error(), "did not report in") {
					t.Errorf("the failure reads %q", got.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("the wait for a supervisor did not end")
			}
		})
	}
}

func TestOnlyOneCallerIsAccepted(t *testing.T) {
	dial, result := listen(t, "the-token", usualTimeouts)
	first := dial()
	first.Write([]byte(Encode(MsgHello, "the-token")))
	got := <-result
	if got.err != nil {
		t.Fatal(got.err)
	}
	defer got.conn.Close()

	second := dial()
	second.Write([]byte(Encode(MsgHello, "the-token")))
	second.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := second.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a second caller with the token was not hung up on (%v)", err)
	}
}

func TestFirstLineWithoutAnEndIsCutOff(t *testing.T) {
	dial, _ := listen(t, "the-token", usualTimeouts)
	caller := dial()
	go caller.Write([]byte(strings.Repeat("x", 1<<20)))
	caller.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := caller.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a caller that sends a megabyte without the end of a line was listened to until the hello's time was up (%v)", err)
	}
}

func TestSupervisorWaitsForItsWelcome(t *testing.T) {
	handover := &Handover{User: "S-1-5-21-1-2-3-1001", Config: []byte(strings.Repeat(`{"log": {}} `, 1<<16))}
	answers := map[string]struct {
		answer   func(conn net.Conn)
		welcomed bool
		sent     string
	}{
		"welcome":                 {func(conn net.Conn) { welcome(conn, nil) }, true, ""},
		"welcome with a handover": {func(conn net.Conn) { go welcome(conn, handover) }, true, handover.encode()},
		"another message":         {func(conn net.Conn) { conn.Write([]byte(Encode(MsgStop, ""))) }, false, ""},
		"a closed line":           {func(conn net.Conn) { conn.Close() }, false, ""},
		"nothing, for long":       {func(conn net.Conn) {}, false, ""},
	}
	for name, c := range answers {
		t.Run(name, func(t *testing.T) {
			dial, result := listen(t, "the-token", usualTimeouts)
			supervisor := dial()
			supervisor.Write([]byte(Encode(MsgHello, "the-token")))
			got := <-result
			if got.err != nil {
				t.Fatal(got.err)
			}
			defer got.conn.Close()

			c.answer(got.conn)
			sent, welcomed := awaitWelcome(supervisor, bufio.NewReader(supervisor), 300*time.Millisecond)
			if welcomed != c.welcomed {
				t.Errorf("the supervisor counts as welcomed: %v, want %v", welcomed, c.welcomed)
			}
			if welcomed && sent != c.sent {
				t.Errorf("the welcome brought %d bytes, want the %d that were sent", len(sent), len(c.sent))
			}
		})
	}
}

func TestWelcomeWithoutAnEndIsCutOff(t *testing.T) {
	dial, result := listen(t, "the-token", usualTimeouts)
	supervisor := dial()
	supervisor.Write([]byte(Encode(MsgHello, "the-token")))
	got := <-result
	if got.err != nil {
		t.Fatal(got.err)
	}
	defer got.conn.Close()
	go func() {
		chunk := []byte(MsgWelcome + " " + strings.Repeat("x", 1<<20))
		for sent := 0; sent < 2*maxWelcome; sent += len(chunk) {
			if _, err := got.conn.Write(chunk); err != nil {
				return
			}
			chunk = chunk[len(MsgWelcome)+1:]
		}
	}()
	began := time.Now()
	if _, welcomed := awaitWelcome(supervisor, bufio.NewReader(supervisor), 30*time.Second); welcomed {
		t.Errorf("a welcome without an end counts as one")
	}
	if waited := time.Since(began); waited > 20*time.Second {
		t.Errorf("the supervisor listened for %v to a line that was too long", waited)
	}
}

func TestHandoverArrivesAsItWasSent(t *testing.T) {
	config := []byte("{\n  \"log\": {\"level\": \"info\"},\r\n  \"note\": \"Привет \\u0000 \x00\"\n}\n")
	sent := &Handover{User: "S-1-5-21-1-2-3-1001", Config: config}
	kind, payload := Decode(Encode(MsgWelcome, sent.encode()))
	got, err := decodeHandover(payload)
	if err != nil || kind != MsgWelcome {
		t.Fatalf("%q: %v", kind, err)
	}
	if got.User != sent.User || string(got.Config) != string(config) {
		t.Errorf("the handover arrived as %q with the config %q", got.User, got.Config)
	}
	if empty := (*Handover)(nil).encode(); empty != "" {
		t.Errorf("a go-sing that was not installed sends %q", empty)
	}
	for _, payload := range []string{"", "S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1001 ", " e30=", "S-1-5-21-1-2-3-1001 not base64!"} {
		if got, err := decodeHandover(payload); err == nil {
			t.Errorf("%q counts as a handover: %+v", payload, got)
		}
	}
}

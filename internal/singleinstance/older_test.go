package singleinstance

import (
	"net"
	"testing"
	"time"
)

func TestOlderRunning(t *testing.T) {
	usual := olderAddress
	t.Cleanup(func() { olderAddress = usual })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	olderAddress = listener.Addr().String()
	// Like go-sing 1.1, which answers every call by hanging up.
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	if !OlderRunning() {
		t.Errorf("an older go-sing that listens is not seen")
	}
	listener.Close()
	if OlderRunning() {
		t.Errorf("an older go-sing is seen after it has stopped listening")
	}
}

// Any program can listen on the port; this test program does, and it is no go-sing.
func TestAProgramThatOnlyListensIsNoOlderGoSing(t *testing.T) {
	usual := olderAddress
	t.Cleanup(func() { olderAddress = usual })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	olderAddress = listener.Addr().String()
	if OlderRunning() {
		t.Errorf("a program that only listens on the port is taken for an older go-sing")
	}
}

// Every start of go-sing waits for this check.
func TestOlderRunningIsQuick(t *testing.T) {
	usual := olderAddress
	t.Cleanup(func() { olderAddress = usual })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	olderAddress = listener.Addr().String()
	listener.Close()

	began := time.Now()
	OlderRunning()
	if took := time.Since(began); took > 300*time.Millisecond {
		t.Errorf("with nothing on the port, the check took %v", took)
	}
}

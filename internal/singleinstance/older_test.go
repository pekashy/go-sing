package singleinstance

import (
	"net"
	"testing"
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

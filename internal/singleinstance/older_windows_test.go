package singleinstance

import (
	"go-sing/config"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestOlderRunning(t *testing.T) {
	usual := olderPort
	t.Cleanup(func() { olderPort = usual })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	olderPort = uint16(listener.Addr().(*net.TCPAddr).Port)

	// Any program can listen on the port; this test program does, and it is no go-sing.
	if program, running := OlderRunning(); running {
		t.Errorf("a program that only listens on the port is taken for an older go-sing: %s", program)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(filepath.Dir(exe), config.GoSingDataDir)
	if err := os.Mkdir(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dataDir)
	program, running := OlderRunning()
	if !running || !sameFile(program, exe) {
		t.Errorf("with a data folder beside it, the program that listens should be taken for an older go-sing; got %q, %v", program, running)
	}

	listener.Close()
	if program, running := OlderRunning(); running {
		t.Errorf("an older go-sing is seen after it has stopped listening: %s", program)
	}
}

func sameFile(a, b string) bool {
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}

func TestIsGoSing(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "go-sing (1).exe")
	if isGoSing(program) {
		t.Errorf("a program with no data folder beside it is taken for a go-sing")
	}
	if err := os.WriteFile(filepath.Join(dir, config.GoSingDataDir), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if isGoSing(program) {
		t.Errorf("a file of the data folder's name is taken for a data folder")
	}
	other := filepath.Join(t.TempDir(), "go-sing.exe")
	if err := os.Mkdir(filepath.Join(filepath.Dir(other), config.GoSingDataDir), 0755); err != nil {
		t.Fatal(err)
	}
	if !isGoSing(other) {
		t.Errorf("a program with a data folder beside it is not taken for a go-sing")
	}
}

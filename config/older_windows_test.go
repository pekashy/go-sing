//go:build windows

package config

import (
	"os"
	"sync"
	"testing"
)

// holdInPlace keeps a file from being removed until the function that it returns is called: Windows removes no file
// that is open, which is what keeps the program of a go-sing that still runs in place.
func holdInPlace(t *testing.T, path string) (letGo func()) {
	t.Helper()
	open, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	letGo = func() { once.Do(func() { open.Close() }) }
	t.Cleanup(letGo)
	return letGo
}

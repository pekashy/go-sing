//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"testing"
)

// holdInPlace keeps a file from being removed until the function that it returns is called.
func holdInPlace(t *testing.T, path string) (letGo func()) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root can remove any file")
	}
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	letGo = func() { os.Chmod(dir, 0755) }
	t.Cleanup(letGo)
	return letGo
}

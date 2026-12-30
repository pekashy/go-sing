//go:build !windows

package layout

import (
	"errors"
	"os"
)

var errNotWindows = errors.New("go-sing is installed on Windows only")

func localAppData() (string, error) {
	return os.UserCacheDir()
}

func adminDir() (AdminDir, error) {
	return AdminDir{}, errNotWindows
}

func TrustedAdminDir() (AdminDir, error) {
	return AdminDir{}, errNotWindows
}

// CurrentUser is empty where go-sing does not tell users apart.
func CurrentUser() string {
	return ""
}

//go:build !windows

package setup

// Main is go-sing's part in its installation, which exists on Windows only.
func Main([]string) int {
	return exitUsage
}

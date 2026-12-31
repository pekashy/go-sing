//go:build !windows

package supervisor

// Main is the supervisor, which exists on Windows only.
func Main([]string) int {
	return 2
}

func GoSingSingBoxes(string) []Running {
	return nil
}

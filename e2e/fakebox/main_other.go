//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "fakebox stands in for sing-box.exe and runs on Windows only")
	os.Exit(1)
}

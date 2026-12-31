// Package layout says where go-sing keeps its files.
//
// A go-sing that its installer put in place has its program in Program Files, where only an administrator can change
// a file, together with the sing-box.exe that the installer brought and the file named Marker. Its window, which runs
// without administrator rights, keeps the settings and the config in the user's own folder. The process that runs
// sing-box keeps sing-box's log and working folder in ProgramData, in a folder that only administrators can write to.
//
// Every other go-sing keeps everything in the folder go-sing-data beside its program, as go-sing 1.2 and earlier did.
package layout

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	// Marker is the file that the installer puts beside go-sing.exe. It is not sing-box.exe, which a virus scanner
	// may take away: a go-sing that lost its sing-box must not begin to keep its files beside its program.
	Marker = "installed.txt"
	// DataDir is the folder beside the program of a go-sing that was not installed.
	DataDir    = "go-sing-data"
	SingBoxExe = "sing-box.exe"
	// LogDir is the folder of sing-box's log, in DataDir or in go-sing's folder in ProgramData.
	LogDir  = "logs"
	LogFile = "sing-box.log"
	// folder is go-sing's folder among the user's local application data, and in ProgramData.
	folder = "go-sing"
)

type Layout struct {
	// AppDir is the folder of go-sing.exe.
	AppDir string
	// Installed is true for a go-sing that its installer put in place.
	Installed bool
}

// Current is the layout of the go-sing that is running.
func Current() (Layout, error) {
	exe, err := os.Executable()
	if err != nil {
		return Layout{}, fmt.Errorf("failed to get executable path: %w", err)
	}
	return In(filepath.Dir(exe)), nil
}

// In is the layout of the go-sing whose program is in appDir.
func In(appDir string) Layout {
	_, err := os.Stat(filepath.Join(appDir, Marker))
	return Layout{AppDir: appDir, Installed: err == nil}
}

// UserDir is where go-sing's window keeps the settings and the config; UserDir does not make the folder.
func (l Layout) UserDir() (string, error) {
	if !l.Installed {
		return filepath.Join(l.AppDir, DataDir), nil
	}
	local, err := localAppData()
	if err != nil {
		return "", fmt.Errorf("failed to find the folder for go-sing's settings: %w", err)
	}
	return filepath.Join(local, folder), nil
}

// SingBox is the sing-box.exe that this go-sing runs.
func (l Layout) SingBox() string {
	if l.Installed {
		return filepath.Join(l.AppDir, SingBoxExe)
	}
	return filepath.Join(l.AppDir, DataDir, SingBoxExe)
}

// LogName is how go-sing names sing-box's log file to the user: in full for an installed go-sing, whose log is far
// from its program.
func (l Layout) LogName() string {
	if l.Installed {
		if dir, err := adminDir(); err == nil {
			return filepath.Join(dir.Logs(), LogFile)
		}
	}
	return LogDir + `\` + LogFile
}

//go:build windows

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type launchRecord struct {
	PID            int      `json:"pid"`
	Args           []string `json:"args"`
	WorkingDir     string   `json:"working_dir"`
	ConfigPath     string   `json:"config_path"`
	Elevated       bool     `json:"elevated"`
	ConsoleWindow  bool     `json:"console_window"`
	ConsoleVisible bool     `json:"console_visible"`
	ExeSize        int64    `json:"exe_size"`
}

// singBoxDir is the folder of sing-box.exe: go-sing's data folder, or the folder of a go-sing that its installer put in place.
func (s *scenario) singBoxDir() string {
	if s.setup != nil && s.setup.current {
		return s.setup.programs
	}
	return s.dataDir
}

func (s *scenario) singBoxLog() string {
	if s.setup != nil && s.setup.current {
		return filepath.Join(s.setup.shared, "logs", "sing-box.log")
	}
	return filepath.Join(s.dataDir, "logs", "sing-box.log")
}

func (s *scenario) launches() []launchRecord {
	files, _ := filepath.Glob(filepath.Join(s.singBoxDir(), "fakebox", "*.json"))
	var records []launchRecord
	for _, file := range files {
		var record launchRecord
		if data, err := os.ReadFile(file); err == nil && json.Unmarshal(data, &record) == nil {
			records = append(records, record)
		}
	}
	return records
}

func (s *scenario) singBoxes() []Process {
	s.t.Helper()
	return processesAt(s.t, filepath.Join(s.singBoxDir(), singBoxExe))
}

func processesAt(t *testing.T, path string) []Process {
	t.Helper()
	processes, err := admin.Processes()
	if err != nil {
		t.Fatal(err)
	}
	var found []Process
	for _, process := range processes {
		if strings.EqualFold(filepath.Clean(process.Path), filepath.Clean(path)) {
			found = append(found, process)
		}
	}
	return found
}

func processesNamed(t *testing.T, name string) []Process {
	t.Helper()
	processes, err := admin.Processes()
	if err != nil {
		t.Fatal(err)
	}
	var found []Process
	for _, process := range processes {
		if strings.EqualFold(process.Name, name) {
			found = append(found, process)
		}
	}
	return found
}

func (s *scenario) waitSingBoxRunning() Process {
	s.t.Helper()
	var running Process
	s.eventually("sing-box should be running", 20*time.Second, func() (bool, string) {
		processes := s.singBoxes()
		if len(processes) == 0 {
			return false, "no sing-box process from this folder"
		}
		running = processes[0]
		return true, ""
	})
	return running
}

func (s *scenario) waitNoSingBox(why string) {
	s.t.Helper()
	s.eventually(why, 15*time.Second, func() (bool, string) {
		processes := s.singBoxes()
		if len(processes) == 0 {
			return true, ""
		}
		return false, fmt.Sprintf("sing-box is still running (pid %d)", processes[0].PID)
	})
}

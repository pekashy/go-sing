//go:build windows

// fakebox stands in for sing-box.exe where a test is about how go-sing runs its child process: it records how it was launched and follows the script in the "fakebox" object of its config.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

type script struct {
	// ExitAfterMs makes the process exit by itself; 0 means run until stopped.
	ExitAfterMs int `json:"exit_after_ms"`
	ExitCode    int `json:"exit_code"`
	// StartDelayMs postpones the "sing-box started" line; SilentStart leaves it out,
	// as a sing-box that fails during start-up does.
	StartDelayMs int  `json:"start_delay_ms"`
	SilentStart  bool `json:"silent_start"`
	// Stderr is printed first, FinalStderr right before a scripted exit.
	Stderr      []string `json:"stderr"`
	FinalStderr []string `json:"final_stderr"`
	// FloodLines log lines are written to stderr at FloodPerSec lines a second.
	FloodLines  int `json:"flood_lines"`
	FloodPerSec int `json:"flood_per_sec"`
	// IgnoreInterrupt keeps the process alive through Ctrl+C, Ctrl+Break and console close.
	IgnoreInterrupt bool `json:"ignore_interrupt"`
}

type launchRecord struct {
	PID            int      `json:"pid"`
	ParentPID      int      `json:"parent_pid"`
	Args           []string `json:"args"`
	WorkingDir     string   `json:"working_dir"`
	ConfigPath     string   `json:"config_path"`
	Elevated       bool     `json:"elevated"`
	ConsoleWindow  bool     `json:"console_window"`
	ConsoleVisible bool     `json:"console_visible"`
	// ExeSize tells the tests which build of the stand-in this is.
	ExeSize   int64  `json:"exe_size"`
	StartedAt string `json:"started_at"`
}

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	user32               = windows.NewLazySystemDLL("user32.dll")
	procGetConsoleWindow = kernel32.NewProc("GetConsoleWindow")
	procIsWindowVisible  = user32.NewProc("IsWindowVisible")
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "version" {
		fmt.Println("sing-box version fakebox")
		return
	}
	// First of all, as sing-box does: an interrupt while it starts up asks it to shut down as well.
	interrupts := make(chan os.Signal, 4)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)

	configPath, workingDir := "", ""
	for i := 1; i < len(os.Args)-1; i++ {
		switch os.Args[i] {
		case "-c", "--config":
			configPath = os.Args[i+1]
		case "-D", "--directory":
			workingDir = os.Args[i+1]
		}
	}
	if len(os.Args) < 2 || os.Args[1] != "run" || configPath == "" {
		fmt.Fprintln(os.Stderr, "FATAL[0000] fakebox: expected: run -c <config> [-D <directory>]")
		os.Exit(2)
	}
	if workingDir != "" {
		if err := os.Chdir(workingDir); err != nil {
			fmt.Fprintf(os.Stderr, "FATAL[0000] chdir %s: %v\n", workingDir, err)
			os.Exit(1)
		}
	}

	recordDir := recordDirectory()
	writeLaunchRecord(recordDir, configPath)

	var plan script
	data, err := os.ReadFile(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL[0000] read config at %s: %v\n", configPath, err)
		os.Exit(1)
	}
	var document struct {
		Fakebox *script `json:"fakebox"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		fmt.Fprintf(os.Stderr, "FATAL[0000] decode config at %s: %v\n", configPath, err)
		os.Exit(1)
	}
	if document.Fakebox != nil {
		plan = *document.Fakebox
	}

	for _, line := range plan.Stderr {
		fmt.Fprintln(os.Stderr, line)
	}
	for started := time.After(time.Duration(plan.StartDelayMs) * time.Millisecond); started != nil; {
		select {
		case sig := <-interrupts:
			answer(sig, plan, recordDir)
		case <-started:
			started = nil
		}
	}
	if !plan.SilentStart {
		fmt.Fprintln(os.Stderr, "INFO[0000] sing-box started (0.00s)")
	}

	var floodDone atomic.Bool
	if plan.FloodLines > 0 {
		go flood(recordDir, plan, &floodDone)
	}

	var deadline <-chan time.Time
	if plan.ExitAfterMs > 0 {
		deadline = time.After(time.Duration(plan.ExitAfterMs) * time.Millisecond)
	}

	for {
		select {
		case sig := <-interrupts:
			answer(sig, plan, recordDir)
		case <-deadline:
			for _, line := range plan.FinalStderr {
				fmt.Fprintln(os.Stderr, line)
			}
			writeExit(recordDir, "script")
			os.Exit(plan.ExitCode)
		}
	}
}

// flood's progress file lets a test see whether the writes keep going or have blocked on a pipe that nobody reads.
func flood(recordDir string, plan script, done *atomic.Bool) {
	perSecond := plan.FloodPerSec
	if perSecond <= 0 {
		perSecond = 1000
	}
	progressPath := filepath.Join(recordDir, strconv.Itoa(os.Getpid())+".flood")
	batch := perSecond / 20
	if batch < 1 {
		batch = 1
	}
	written := 0
	for written < plan.FloodLines {
		for i := 0; i < batch && written < plan.FloodLines; i++ {
			written++
			fmt.Fprintf(os.Stderr, "+0000 %s INFO [%d 0ms] inbound/tun[tun-in]: inbound connection from 172.19.0.1:%d\n",
				time.Now().Format("2006-01-02 15:04:05"), 1000000+written, 40000+written%20000)
		}
		os.WriteFile(progressPath, []byte(strconv.Itoa(written)), 0644)
		time.Sleep(50 * time.Millisecond)
	}
	done.Store(true)
	os.WriteFile(progressPath, []byte(strconv.Itoa(written)+" done"), 0644)
}

// recordDirectory is next to the executable, because that is the one place both
// the tests and a fakebox started through an elevated cmd.exe can agree on.
func recordDirectory() string {
	exe, err := os.Executable()
	if err != nil {
		exe = os.Args[0]
	}
	dir := filepath.Join(filepath.Dir(exe), "fakebox")
	os.MkdirAll(dir, 0755)
	return dir
}

func writeLaunchRecord(recordDir, configPath string) {
	workingDir, _ := os.Getwd()
	console, _, _ := procGetConsoleWindow.Call()
	visible := false
	if console != 0 {
		ret, _, _ := procIsWindowVisible.Call(console)
		visible = ret != 0
	}
	var exeSize int64
	if exe, err := os.Executable(); err == nil {
		if info, err := os.Stat(exe); err == nil {
			exeSize = info.Size()
		}
	}
	record := launchRecord{
		ExeSize:        exeSize,
		PID:            os.Getpid(),
		ParentPID:      os.Getppid(),
		Args:           os.Args,
		WorkingDir:     workingDir,
		ConfigPath:     configPath,
		Elevated:       windows.GetCurrentProcessToken().IsElevated(),
		ConsoleWindow:  console != 0,
		ConsoleVisible: visible,
		StartedAt:      time.Now().Format(time.RFC3339Nano),
	}
	data, _ := json.MarshalIndent(record, "", "  ")
	os.WriteFile(filepath.Join(recordDir, strconv.Itoa(os.Getpid())+".json"), data, 0644)
}

// answer is what sing-box does on an interrupt: it shuts down, unless the script says that it hangs.
func answer(sig os.Signal, plan script, recordDir string) {
	if plan.IgnoreInterrupt {
		fmt.Fprintf(os.Stderr, "WARN[0000] fakebox: ignoring %v\n", sig)
		return
	}
	fmt.Fprintln(os.Stderr, "INFO[0000] sing-box closed")
	writeExit(recordDir, "interrupt")
	os.Exit(0)
}

func writeExit(recordDir, reason string) {
	os.WriteFile(filepath.Join(recordDir, strconv.Itoa(os.Getpid())+".exit"), []byte(reason), 0644)
}

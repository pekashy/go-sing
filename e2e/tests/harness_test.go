//go:build windows

package e2e

import (
	"archive/zip"
	"bytes"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

var (
	flagAgent     = flag.String("e2e.agent", "", "internal: serve as the elevated agent on this address")
	flagToken     = flag.String("e2e.token", "", "internal: the agent's access token")
	flagParent    = flag.Uint("e2e.parent", 0, "internal: the process the agent works for")
	flagAgentUser = flag.Bool("e2e.agent-user", false, "internal: serve as the agent of another user, without administrator rights")

	flagBin    = flag.String("e2e.bin", "", "directory with go-sing.exe, the OpenGL DLLs, fakebox.exe and the sing-box archive (default: next to this program)")
	flagWork   = flag.String("e2e.work", "", "scratch directory (default: a 'work' directory next to the bin directory)")
	flagLog    = flag.String("e2e.log", "", "write the test output to this file; the exit code goes to <file>.exit")
	flagHost   = flag.String("e2e.host", "", "URL of the helper on the VM's host, for UAC key presses and screenshots")
	flagScale  = flag.Float64("e2e.scale", 1, "multiply every timeout by this factor, for slow machines")
	flagDone   = flag.String("e2e.done", "", "a file that names the tests an earlier part of the run has finished, one a line; they do not run again")
	flagSpoil  = flag.String("e2e.spoil", "", `to try the restart of the machine: "after:<test>" or "before:<test>" counts as a process that cannot be ended, "device:<test>" as a tunnel device that stays, "stuck:<test>" as a test that does not end`)
	flagRecord = flag.Bool("e2e.record", false, "film every test and take a picture of the screen as it ends, with a strip on the screen that says what the test does and which go-sing and sing-box processes there are")
	// The machine's own user is an administrator; a test that has another user ask for administrator rights types
	// this password into Windows' prompt, as a user who asks an administrator for help does.
	flagPassword = flag.String("e2e.password", "", "the password of the user that the tests run as, for the tests that type it into Windows' prompt")
)

const (
	windowTitle = "Go Sing VPN Client"
	goSingExe   = "go-sing.exe"
	singBoxExe  = "sing-box.exe"
	dataDirName = "go-sing-data"
	rootDrive   = `R:\`
)

var (
	user  Sys = &localSys{}
	admin Sys
	agent *remoteSys
	host  hostLink

	binDir, workDir string
	fakebox         []byte
	realSingBox     []byte
	realArchive     []byte
	realArchivePath string
)

func TestMain(m *testing.M) {
	flag.Parse()
	if *flagAgent != "" {
		if err := runAgent(*flagAgent, *flagToken, uint32(*flagParent), *flagAgentUser); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(runTests(m))
}

func runTests(m *testing.M) (code int) {
	if *flagLog != "" {
		// This program has no console (so that it opens no window), and so no standard output.
		output, err := os.Create(*flagLog)
		if err != nil {
			return 2
		}
		defer output.Close()
		os.Stdout, os.Stderr = output, output
		debug.SetCrashOutput(output, debug.CrashOptions{})
		defer func() { recordExit(code) }()
	}

	if err := prepare(); err != nil {
		fmt.Fprintln(os.Stdout, "cannot run the end-to-end tests:", err)
		return 2
	}
	defer agent.stop()
	if err := skipDone(); err != nil {
		fmt.Fprintln(os.Stdout, "cannot run the end-to-end tests:", err)
		return 2
	}
	return m.Run()
}

func skipDone() error {
	if *flagDone == "" {
		return nil
	}
	names, err := os.ReadFile(*flagDone)
	if err != nil {
		return err
	}
	var patterns []string
	for _, name := range strings.Fields(string(names)) {
		elements := strings.Split(name, "/")
		for i, element := range elements {
			elements[i] = "^" + regexp.QuoteMeta(element) + "$"
		}
		patterns = append(patterns, strings.Join(elements, "/"))
	}
	// Go stops at the first pattern that matches a name even in part, so a pattern with a slash in front of these would run every finished test again.
	if given := flag.Lookup("test.skip").Value.String(); given != "" {
		patterns = append(patterns, given)
	}
	return flag.Set("test.skip", strings.Join(patterns, "|"))
}

func recordExit(code int) {
	if *flagLog != "" {
		os.WriteFile(*flagLog+".exit", []byte(fmt.Sprint(code)), 0644)
	}
}

func prepare() error {
	if isElevated() {
		return fmt.Errorf("start the tests without administrator rights: they launch go-sing the way a user does")
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	binDir = *flagBin
	if binDir == "" {
		binDir = filepath.Dir(exe)
	}
	workDir = *flagWork
	if workDir == "" {
		workDir = filepath.Join(filepath.Dir(binDir), "work")
	}
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return err
	}

	if fakebox, err = os.ReadFile(filepath.Join(binDir, "fakebox.exe")); err != nil {
		return err
	}
	archives, _ := filepath.Glob(filepath.Join(binDir, "sing-box-*.zip"))
	if len(archives) != 1 {
		return fmt.Errorf("want exactly one sing-box-*.zip in %s, found %d", binDir, len(archives))
	}
	if realArchive, err = os.ReadFile(archives[0]); err != nil {
		return err
	}
	if realArchivePath, realSingBox, err = findInZip(realArchive, singBoxExe); err != nil {
		return err
	}

	host = hostLink{url: strings.TrimRight(*flagHost, "/"), client: &http.Client{Timeout: 30 * time.Second}}

	if agent, err = startAgent(); err != nil {
		return err
	}
	admin = agent
	// A previous run that was cut short may have left the prompt switched on.
	if err := admin.SetConsentPrompt(false); err != nil {
		return err
	}
	if *flagRecord {
		if !host.available() {
			return fmt.Errorf("-e2e.record needs the helper on the VM's host: run with -e2e.host")
		}
		if bar, err = startBar(); err != nil {
			return err
		}
		user, admin = narrated{user, ""}, narrated{admin, " as administrator"}
	}
	return nil
}

func findInZip(archive []byte, baseName string) (string, []byte, error) {
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return "", nil, err
	}
	for _, file := range reader.File {
		if filepath.Base(file.Name) != baseName {
			continue
		}
		content, err := file.Open()
		if err != nil {
			return "", nil, err
		}
		defer content.Close()
		data, err := io.ReadAll(content)
		return file.Name, data, err
	}
	return "", nil, fmt.Errorf("no %s in the archive", baseName)
}

func scaled(duration time.Duration) time.Duration {
	return time.Duration(float64(duration) * *flagScale)
}

// hostLink reaches a helper outside the virtual machine: only real key presses get past the UAC prompt, and only a screenshot of the whole screen shows it.
type hostLink struct {
	url    string
	client *http.Client
}

func (h hostLink) available() bool { return h.url != "" }

func (h hostLink) get(path string, query url.Values) error {
	response, err := h.client.Get(h.url + path + "?" + query.Encode())
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		return fmt.Errorf("host helper: %s", strings.TrimSpace(string(body)))
	}
	return nil
}

func (h hostLink) pressKey(key string) error {
	bar.say("press %s on the keyboard", key)
	return h.get("/key", url.Values{"key": {key}})
}

func (h hostLink) screenshot(name string) {
	if !h.available() {
		return
	}
	if bar != nil {
		bar.refresh()
		// Windows draws the strip's new text a moment after it is set, and fades a window that closes.
		time.Sleep(400 * time.Millisecond)
	}
	h.get("/screenshot", url.Values{"name": {name}})
}

func (h hostLink) film(name string) error {
	return h.get("/film", url.Values{"name": {name}})
}

func (h hostLink) cut(name string) {
	h.get("/cut", url.Values{"name": {name}})
}

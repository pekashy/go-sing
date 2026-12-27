//go:build windows

package e2e

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"runtime/pprof"
	"strings"
	"testing"
	"time"
)

var (
	flagAgent  = flag.String("e2e.agent", "", "internal: serve as the elevated agent on this address")
	flagToken  = flag.String("e2e.token", "", "internal: the agent's access token")
	flagParent = flag.Uint("e2e.parent", 0, "internal: the process the agent works for")

	flagBin   = flag.String("e2e.bin", "", "directory with go-sing.exe, the OpenGL DLLs, fakebox.exe and the sing-box archive (default: next to this program)")
	flagWork  = flag.String("e2e.work", "", "scratch directory (default: a 'work' directory next to the bin directory)")
	flagLog   = flag.String("e2e.log", "", "write the test output to this file; the exit code goes to <file>.exit")
	flagHost  = flag.String("e2e.host", "", "URL of the helper on the VM's host, for UAC key presses and screenshots")
	flagScale = flag.Float64("e2e.scale", 1, "multiply every timeout by this factor, for slow machines")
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
		if err := runAgent(*flagAgent, *flagToken, uint32(*flagParent)); err != nil {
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
	defer admin.(*remoteSys).stop()
	return m.Run()
}

func recordExit(code int) {
	if *flagLog != "" {
		os.WriteFile(*flagLog+".exit", []byte(fmt.Sprint(code)), 0644)
	}
}

// testLimit is several times what the slowest test takes; one that runs longer is stuck.
const testLimit = 10 * time.Minute

// exitStuck is the exit code of a run that a stuck test cut short.
const exitStuck = 3

// endRunIfStuck keeps one test that never returns from holding up the run for hours.
func (s *scenario) endRunIfStuck() {
	started := time.Now()
	stuck := time.AfterFunc(scaled(testLimit), func() {
		fmt.Printf("--- FAIL: %s (%.2fs)\n", s.t.Name(), time.Since(started).Seconds())
		fmt.Printf("FAIL: %s did not end within %v, so the run stops here; the stacks of all goroutines follow\n", s.t.Name(), scaled(testLimit))
		pprof.Lookup("goroutine").WriteTo(os.Stdout, 2)
		// Without the closing line that a finished run prints, test2json drops the failure above.
		fmt.Println("FAIL")
		host.screenshot(s.name + "__stuck")
		recordExit(exitStuck)
		os.Exit(exitStuck)
	})
	s.t.Cleanup(func() { stuck.Stop() })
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

	agent, err := startAgent()
	if err != nil {
		return err
	}
	admin = agent
	// A previous run that was cut short may have left the prompt switched on.
	return admin.SetConsentPrompt(false)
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

// hostLink reaches a helper outside the virtual machine. Only real key presses get
// past the UAC prompt, and only a screenshot of the whole screen shows it.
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
	return h.get("/key", url.Values{"key": {key}})
}

func (h hostLink) screenshot(name string) {
	if h.available() {
		h.get("/screenshot", url.Values{"name": {name}})
	}
}

type dirKind int

const (
	plainDir dirKind = iota
	// oddDir is the kind of folder Windows itself makes: spaces, brackets, Cyrillic.
	oddDir
	// rootDir is the root of a drive, where the folder's path ends in a backslash.
	rootDir
)

// scenario is one test's world: a folder with go-sing in it, and the servers that
// go-sing will find when it looks for its delivery config and its subscription.
type scenario struct {
	t       *testing.T
	admin   bool
	name    string
	home    string
	dir     string
	dataDir string
	content *ContentServer
	// deliveryURL is where go-sing is told to look for its delivery config.
	deliveryURL string
	app         *App
}

var unsafeInName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func newScenario(t *testing.T, elevated bool) *scenario {
	return newScenarioIn(t, elevated, plainDir)
}

func newScenarioIn(t *testing.T, elevated bool, kind dirKind) *scenario {
	t.Helper()
	s := &scenario{t: t, admin: elevated, name: unsafeInName.ReplaceAllString(t.Name(), "_")}
	s.endRunIfStuck()
	killLeftovers(t)

	s.home = filepath.Join(workDir, s.name)
	os.RemoveAll(s.home)
	if err := os.MkdirAll(s.home, 0755); err != nil {
		t.Fatal(err)
	}
	switch kind {
	case plainDir:
		s.dir = filepath.Join(s.home, "app")
	case oddDir:
		s.dir = filepath.Join(s.home, "Новая папка (2)", "go sing")
	case rootDir:
		s.dir = rootDrive
		clearRootDrive()
		t.Cleanup(clearRootDrive)
	}
	s.dataDir = filepath.Join(s.dir, dataDirName)
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{goSingExe, "opengl32.dll", "libgallium_wgl.dll"} {
		if err := placeFile(filepath.Join(binDir, name), filepath.Join(s.dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	content, err := newContentServer()
	if err != nil {
		t.Fatal(err)
	}
	s.content = content
	s.deliveryURL = content.URL + "/delivery"

	// Registered before any process is started, so that it runs after their own cleanups.
	t.Cleanup(func() {
		if t.Failed() {
			s.reportFailure()
		}
		killLeftovers(t)
		content.Close()
		if !t.Failed() {
			os.RemoveAll(s.home)
		}
	})
	return s
}

func clearRootDrive() {
	for _, name := range []string{goSingExe, "opengl32.dll", "libgallium_wgl.dll", dataDirName} {
		os.RemoveAll(filepath.Join(rootDrive, name))
	}
}

func placeFile(source, target string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	// Windows keeps the files of a program that has just ended locked for a moment.
	for attempt := 0; attempt < 50; attempt++ {
		os.Remove(target)
		if os.Link(source, target) == nil {
			return nil
		}
		if err = os.WriteFile(target, data, 0755); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

// killLeftovers ends whatever an earlier test may have left running, and waits
// until go-sing's single-instance lock is free again.
func killLeftovers(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(scaled(20 * time.Second))
	for {
		processes, err := admin.Processes()
		if err != nil {
			t.Fatal(err)
		}
		remaining := 0
		for _, process := range processes {
			switch strings.ToLower(process.Name) {
			case goSingExe, singBoxExe, "fakebox.exe", "consent.exe":
				if strings.EqualFold(process.Name, "consent.exe") {
					host.pressKey("esc")
				} else {
					admin.Kill(process.PID)
				}
				remaining++
			}
		}
		if remaining == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("could not clear processes left by an earlier test")
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (s *scenario) reportFailure() {
	t := s.t
	host.screenshot(s.name)
	if s.app != nil {
		if state, err := s.app.State(); err == nil {
			t.Logf("go-sing's log window at the time of the failure:\n%s", indent(lastLines(state.Logs, 40)))
		} else {
			t.Logf("go-sing did not answer at the time of the failure: %v", err)
		}
		if crash := s.app.crash(); crash != "" {
			t.Logf("go-sing crashed:\n%s", indent(crash))
		} else if stderr := strings.TrimSpace(withoutThreadReports(s.app.Stderr())); stderr != "" {
			t.Logf("go-sing's standard error (wrong-thread reports left out):\n%s", indent(lastLines(stderr, 30)))
		}
	}
	if log, err := os.ReadFile(filepath.Join(s.dataDir, "logs", "sing-box.log")); err == nil && len(log) > 0 {
		t.Logf("logs\\sing-box.log:\n%s", indent(lastLines(string(log), 20)))
	}
	if processes, err := admin.Processes(); err == nil {
		var lines []string
		for _, process := range processes {
			switch strings.ToLower(process.Name) {
			case goSingExe, singBoxExe, "cmd.exe", "taskkill.exe", "consent.exe", "conhost.exe":
				lines = append(lines, fmt.Sprintf("%-14s pid %-6d parent %-6d elevated=%-5v %s",
					process.Name, process.PID, process.Parent, process.Elevated, process.Path))
			}
		}
		t.Logf("related processes:\n%s", indent(strings.Join(lines, "\n")))
	}
}

func lastLines(text string, count int) string {
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	if len(lines) > count {
		lines = append([]string{fmt.Sprintf("... (%d earlier lines)", len(lines)-count)}, lines[len(lines)-count:]...)
	}
	return strings.Join(lines, "\n")
}

func indent(text string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(text, "\r\n"), "\n", "\n    ")
}

const threadReport = "Error in Fyne call thread"

func withoutThreadReports(stderr string) string {
	var kept []string
	lines := strings.Split(stderr, "\n")
	for i := 0; i < len(lines); i++ {
		if strings.Contains(lines[i], threadReport) {
			i++ // the "From:" line that follows
			continue
		}
		kept = append(kept, lines[i])
	}
	return strings.Join(kept, "\n")
}

// eventually polls until the check holds, and fails the test with the check's last
// explanation when it does not hold in time.
func (s *scenario) eventually(what string, timeout time.Duration, check func() (bool, string)) {
	s.t.Helper()
	if detail, ok := s.wait(timeout, check); !ok {
		s.t.Fatalf("%s: not within %v: %s", what, scaled(timeout), detail)
	}
}

func (s *scenario) wait(timeout time.Duration, check func() (bool, string)) (string, bool) {
	deadline := time.Now().Add(scaled(timeout))
	for {
		ok, detail := check()
		if ok {
			return detail, true
		}
		if time.Now().After(deadline) {
			return detail, false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// throughout fails the test if the check stops holding at any moment of the period.
func (s *scenario) throughout(what string, period time.Duration, check func() (bool, string)) {
	s.t.Helper()
	deadline := time.Now().Add(scaled(period))
	for time.Now().Before(deadline) {
		if ok, detail := check(); !ok {
			s.t.Fatalf("%s: %s", what, detail)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// release publishes a sing-box build on the content server and returns the
// delivery config that points at it.
func (s *scenario) release(version string, exe []byte) Delivery {
	inArchive := "sing-box-" + version + "-windows-amd64/" + singBoxExe
	archive := "/release/sing-box-" + version + ".zip"
	s.content.Handle(archive, serveBytes(makeZip(inArchive, exe), "application/zip"))
	s.content.Handle("/license", serveBytes([]byte("the sing-box licence, as served to the tests\n"), "text/plain"))
	return Delivery{
		DefaultSubscriptionURL: s.content.URL + "/sub/default",
		SingBoxLicenseFile:     s.content.URL + "/license",
		SingBoxZipURL:          s.content.URL + archive,
		SingBoxVersion:         version,
		InArchiveExecPath:      inArchive,
	}
}

func (s *scenario) archivePath(version string) string {
	return "/release/sing-box-" + version + ".zip"
}

func (s *scenario) serveSubscription(name, body string) string {
	s.content.Handle("/sub/"+name, serveBytes([]byte(body), "application/json"))
	return s.content.URL + "/sub/" + name
}

type appConfig struct {
	SubscriptionURL       string `json:"subscription_url"`
	CurrentSingBoxVersion string `json:"current_sing_box_version"`
}

func (s *scenario) writeData(name string, content []byte) {
	s.t.Helper()
	path := filepath.Join(s.dataDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0755); err != nil {
		s.t.Fatal(err)
	}
}

func (s *scenario) readData(name string) string {
	data, _ := os.ReadFile(filepath.Join(s.dataDir, name))
	return string(data)
}

func (s *scenario) savedAppConfig() appConfig {
	var saved appConfig
	json.Unmarshal([]byte(s.readData("app_config.json")), &saved)
	return saved
}

// install puts go-sing's folder in the state an earlier session would have left.
func (s *scenario) install(exe []byte, version, subscriptionURL, config string) {
	s.writeData(singBoxExe, exe)
	saved, _ := json.MarshalIndent(appConfig{SubscriptionURL: subscriptionURL, CurrentSingBoxVersion: version}, "", "  ")
	s.writeData("app_config.json", saved)
	if config != "" {
		s.writeData("config.json", []byte(config))
	}
}

const installedVersion = "1.0.0-e2e"

// installed is the common starting point: sing-box is in place (here: the stand-in
// whose behaviour the config scripts), the subscription is saved and reachable.
func (s *scenario) installed(config string) *App {
	s.t.Helper()
	return s.installedWith(fakebox, config)
}

func (s *scenario) installedWith(exe []byte, config string) *App {
	s.t.Helper()
	s.content.ServeJSON("/delivery", s.release(installedVersion, exe))
	subscription := s.serveSubscription("main", config)
	s.install(exe, installedVersion, subscription, config)
	app := s.launch()
	app.waitForStart("Start", true)
	return app
}

// fakeConfig is a config for the stand-in sing-box; marker makes it recognisable
// and script says how the stand-in should behave. The log section is what makes
// it pass for a sing-box config.
func fakeConfig(marker string, script map[string]any) string {
	document := map[string]any{"marker": marker, "log": map[string]any{"level": "info"}}
	if script != nil {
		document["fakebox"] = script
	}
	body, _ := json.MarshalIndent(document, "", "  ")
	return string(body)
}

func fakeVariant(tag string) []byte {
	return append(append([]byte(nil), fakebox...), []byte("\nvariant:"+tag+"\n")...)
}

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

// launches reads what every start of the stand-in sing-box wrote about itself.
func (s *scenario) launches() []launchRecord {
	files, _ := filepath.Glob(filepath.Join(s.dataDir, "fakebox", "*.json"))
	var records []launchRecord
	for _, file := range files {
		var record launchRecord
		if data, err := os.ReadFile(file); err == nil && json.Unmarshal(data, &record) == nil {
			records = append(records, record)
		}
	}
	return records
}

// singBoxes lists the running sing-box processes that were started from this
// scenario's folder.
func (s *scenario) singBoxes() []Process {
	s.t.Helper()
	return processesAt(s.t, filepath.Join(s.dataDir, singBoxExe))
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

// App is one running go-sing.
type App struct {
	s          *scenario
	PID        uint32
	control    string
	spawner    Sys
	stderrPath string
	client     *http.Client
}

type Button struct {
	ID      string  `json:"id"`
	Text    string  `json:"text"`
	Enabled bool    `json:"enabled"`
	X       float32 `json:"x"`
	Y       float32 `json:"y"`
	Width   float32 `json:"width"`
	Height  float32 `json:"height"`
}

type TrayItem struct {
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}

// State is what go-sing shows: its buttons, its tray menu, and its three texts.
type State struct {
	Buttons []Button   `json:"buttons"`
	Tray    []TrayItem `json:"tray"`
	URL     string     `json:"url"`
	Config  string     `json:"config"`
	Logs    string     `json:"logs"`
}

// Button finds a button by its id ("start", "stop") or, failing that, by its label.
func (state State) Button(name string) Button {
	for _, button := range state.Buttons {
		if button.ID == name {
			return button
		}
	}
	for _, button := range state.Buttons {
		if button.Text == name {
			return button
		}
	}
	return Button{}
}

func (state State) TrayItem(labelPrefix string) TrayItem {
	for _, item := range state.Tray {
		if strings.HasPrefix(item.Label, labelPrefix) {
			return item
		}
	}
	return TrayItem{}
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// launch starts go-sing: as a plain child process, which is what a double click
// gives, or from the elevated agent, which is what "Run as administrator" gives.
func (s *scenario) launch() *App {
	s.t.Helper()
	s.app = s.launchAnother()
	return s.app
}

// launchAnother starts go-sing without making it the scenario's main instance.
func (s *scenario) launchAnother() *App {
	s.t.Helper()
	return s.launchAs(s.admin)
}

func (s *scenario) launchAs(elevated bool) *App {
	s.t.Helper()
	port := freePort(s.t)
	app := &App{
		s:          s,
		control:    fmt.Sprintf("http://127.0.0.1:%d", port),
		spawner:    user,
		stderrPath: filepath.Join(s.home, fmt.Sprintf("go-sing-%d.stderr.log", port)),
		client:     &http.Client{Timeout: scaled(5 * time.Second)},
	}
	if elevated {
		app.spawner = admin
	}
	pid, err := app.spawner.Spawn(SpawnRequest{
		Exe: filepath.Join(s.dir, goSingExe),
		Dir: s.dir,
		Env: map[string]string{
			"GO_SING_DELIVERY_URL": s.deliveryURL,
			"GO_SING_AUTOMATION":   fmt.Sprintf("127.0.0.1:%d", port),
			"GALLIUM_DRIVER":       "llvmpipe",
		},
		Stderr: app.stderrPath,
	})
	if err != nil {
		s.t.Fatal(err)
	}
	app.PID = pid
	return app
}

func (a *App) Stderr() string {
	data, _ := os.ReadFile(a.stderrPath)
	return string(data)
}

// crash returns what the Go runtime printed if go-sing died of a runtime error.
func (a *App) crash() string {
	stderr := a.Stderr()
	for _, marker := range []string{"fatal error: ", "panic: "} {
		if at := strings.Index(stderr, marker); at >= 0 {
			return firstLines(stderr[at:], 14)
		}
	}
	return ""
}

// exitReason describes how a go-sing that is no longer running ended.
func (a *App) exitReason() string {
	result, _ := a.spawner.Wait(a.PID, 0)
	reason := fmt.Sprintf("it exited with code %d", result.Code)
	if crash := a.crash(); crash != "" {
		reason += " after crashing:\n" + indent(crash)
	}
	return reason
}

func firstLines(text string, count int) string {
	lines := strings.SplitN(text, "\n", count+1)
	if len(lines) > count {
		lines = lines[:count]
	}
	return strings.Join(lines, "\n")
}

func (a *App) State() (State, error) {
	var state State
	response, err := a.client.Get(a.control + "/state")
	if err != nil {
		return state, err
	}
	defer response.Body.Close()
	return state, json.NewDecoder(response.Body).Decode(&state)
}

func (a *App) post(path string, query url.Values, body string) (int, error) {
	response, err := a.client.Post(a.control+path+"?"+query.Encode(), "text/plain", strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	response.Body.Close()
	return response.StatusCode, nil
}

// press clicks a button of the window; it reports false when the button is
// disabled, as a click on it would then do nothing.
func (a *App) press(button string) bool {
	a.s.t.Helper()
	query := url.Values{"text": {button}}
	if button == "start" || button == "stop" {
		query = url.Values{"id": {button}}
	}
	status, err := a.post("/tap", query, "")
	if err != nil {
		a.s.t.Fatalf("press %q: go-sing did not answer: %v", button, err)
	}
	if status == http.StatusNotFound {
		a.s.t.Fatalf("press %q: the window has no such button", button)
	}
	return status == http.StatusNoContent
}

func (a *App) mustPress(button string) {
	a.s.t.Helper()
	if !a.press(button) {
		a.s.t.Fatalf("the %q button is disabled", button)
	}
}

// choose picks an item of the tray icon's menu; false means the item is greyed out.
func (a *App) choose(item string) bool {
	a.s.t.Helper()
	status, err := a.post("/tray", url.Values{"label": {item}}, "")
	if err != nil {
		a.s.t.Fatalf("tray menu %q: go-sing did not answer: %v", item, err)
	}
	if status == http.StatusNotFound {
		a.s.t.Fatalf("the tray menu has no %q item", item)
	}
	return status == http.StatusNoContent
}

// quit presses a control that ends go-sing; the process may be gone before it answers.
func (a *App) quit(fromTray bool) {
	if fromTray {
		a.post("/tray", url.Values{"label": {"Quit"}}, "")
	} else {
		a.post("/tap", url.Values{"text": {"Quit"}}, "")
	}
}

func (a *App) typeURL(text string) {
	a.s.t.Helper()
	if _, err := a.post("/url", nil, text); err != nil {
		a.s.t.Fatalf("type the subscription URL: go-sing did not answer: %v", err)
	}
}

func (a *App) waitForState(what string, timeout time.Duration, check func(State) (bool, string)) State {
	a.s.t.Helper()
	var last State
	a.s.eventually(what, timeout, func() (bool, string) {
		state, err := a.State()
		if err != nil {
			if !a.running() {
				a.s.t.Fatalf("%s: go-sing is no longer running: %s", what, a.exitReason())
			}
			return false, "go-sing does not answer: " + err.Error()
		}
		last = state
		return check(state)
	})
	return last
}

// waitForStart waits until the Start button reads as given and is enabled or not.
func (a *App) waitForStart(label string, enabled bool) State {
	a.s.t.Helper()
	return a.waitForState(fmt.Sprintf("the Start button should read %q, enabled=%v", label, enabled), 60*time.Second,
		func(state State) (bool, string) {
			button := state.Button("start")
			return button.Text == label && button.Enabled == enabled,
				fmt.Sprintf("it reads %q, enabled=%v", button.Text, button.Enabled)
		})
}

// waitRunning waits until the window shows the VPN as running: Stop enabled, and
// Start disabled under its own name, which it loses while the VPN is on its way up.
func (a *App) waitRunning() State {
	a.s.t.Helper()
	return a.waitForState("the window should show the VPN as running", 20*time.Second, func(state State) (bool, string) {
		start, stop := state.Button("start"), state.Button("stop")
		return start.Text == "Start" && !start.Enabled && stop.Enabled,
			fmt.Sprintf("Start reads %q and enabled=%v, Stop enabled=%v", start.Text, start.Enabled, stop.Enabled)
	})
}

// waitStopped waits until the window shows the VPN as stopped: Start enabled, Stop not.
func (a *App) waitStopped() State {
	a.s.t.Helper()
	return a.waitForState("the window should show the VPN as stopped", 20*time.Second, func(state State) (bool, string) {
		start, stop := state.Button("start"), state.Button("stop")
		return start.Enabled && !stop.Enabled, fmt.Sprintf("Start enabled=%v, Stop enabled=%v", start.Enabled, stop.Enabled)
	})
}

func (a *App) waitForLog(text string, timeout time.Duration) State {
	a.s.t.Helper()
	return a.waitForState(fmt.Sprintf("the log window should show %q", text), timeout, func(state State) (bool, string) {
		return strings.Contains(state.Logs, text), "it shows:\n" + indent(lastLines(state.Logs, 15))
	})
}

// assertNoConnectionClaimed watches the log window for a while, because a message
// can reach it some seconds after the event it is about.
func (a *App) assertNoConnectionClaimed(although string) {
	a.s.t.Helper()
	a.s.throughout("the log window should not say that the VPN is connected", 8*time.Second, func() (bool, string) {
		logs := a.logs()
		for _, claim := range []string{"VPN connection established", "Connected to server"} {
			if strings.Contains(logs, claim) {
				return false, fmt.Sprintf("it says %q although %s", claim, although)
			}
		}
		return true, ""
	})
}

func (a *App) logs() string {
	a.s.t.Helper()
	state, err := a.State()
	if err != nil {
		a.s.t.Fatalf("go-sing does not answer: %v", err)
	}
	return state.Logs
}

// window finds go-sing's main window.
func (a *App) window() (Window, bool) {
	windows, err := admin.Windows()
	if err != nil {
		a.s.t.Fatal(err)
	}
	for _, window := range windows {
		if window.PID == a.PID && strings.HasPrefix(window.Title, windowTitle) {
			return window, true
		}
	}
	return Window{}, false
}

func (a *App) waitWindow(visible bool, timeout time.Duration) Window {
	a.s.t.Helper()
	var found Window
	a.s.eventually(fmt.Sprintf("go-sing's window should be visible=%v", visible), timeout, func() (bool, string) {
		window, ok := a.window()
		if !ok {
			return false, "go-sing has no window"
		}
		found = window
		return window.Visible == visible, fmt.Sprintf("visible=%v", window.Visible)
	})
	return found
}

// responsive tells whether the window still reacts, the opposite of "Not responding".
func (a *App) responsive() (bool, string) {
	window, ok := a.window()
	if !ok {
		return false, "go-sing has no window"
	}
	alive, err := admin.WindowResponds(window.Handle, scaled(3*time.Second))
	if err != nil {
		return false, err.Error()
	}
	if !alive {
		return false, "the window does not take messages (Windows shows it as \"Not responding\")"
	}
	if _, err := a.State(); err != nil {
		return false, "the user interface thread does not answer: " + err.Error()
	}
	return true, ""
}

func (a *App) running() bool {
	result, err := a.spawner.Wait(a.PID, 0)
	return err == nil && !result.Exited
}

// waitExit waits for go-sing to end and returns its exit code.
func (a *App) waitExit(timeout time.Duration) int {
	a.s.t.Helper()
	result, err := a.spawner.Wait(a.PID, scaled(timeout))
	if err != nil {
		a.s.t.Fatal(err)
	}
	if !result.Exited {
		a.s.t.Fatalf("go-sing is still running %v after it was told to quit", scaled(timeout))
	}
	return result.Code
}

func (a *App) kill() {
	a.s.t.Helper()
	if err := admin.Kill(a.PID); err != nil {
		a.s.t.Fatal(err)
	}
	a.spawner.Wait(a.PID, scaled(10*time.Second))
}

// modes runs a test twice: with go-sing started normally, where it must ask Windows
// to elevate sing-box, and with go-sing itself run as administrator, where it
// starts sing-box directly. The two are separate code paths in go-sing.
func modes(t *testing.T, test func(t *testing.T, elevated bool)) {
	t.Run("user", func(t *testing.T) { test(t, false) })
	t.Run("admin", func(t *testing.T) { test(t, true) })
}

package vpn

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go-sing/config"
	"go-sing/internal/supervisor"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const inArchivePath = "sing-box-1.0-windows-amd64/sing-box.exe"

type deliveryServer struct {
	server *httptest.Server

	mutex   sync.Mutex
	hits    map[string]int
	breaks  map[string]int
	down    bool
	stall   bool
	silent  bool
	version string
	path    string
	archive []byte
	// checksum is what the delivery config gives as the archive's SHA-256; empty means the true one.
	checksum string
}

func newDeliveryServer(t *testing.T, version string, archive []byte) *deliveryServer {
	t.Helper()
	d := &deliveryServer{hits: map[string]int{}, version: version, path: inArchivePath, archive: archive}
	d.server = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.server.Close)
	t.Setenv(config.DeliveryConfigURLEnv, d.server.URL+"/delivery")
	return d
}

func (d *deliveryServer) serve(w http.ResponseWriter, r *http.Request) {
	d.mutex.Lock()
	d.hits[r.URL.Path]++
	broken := d.breaks[r.URL.Path] > 0
	if broken {
		d.breaks[r.URL.Path]--
	}
	down, stall, silent, version, path, archive, checksum := d.down, d.stall, d.silent, d.version, d.path, d.archive, d.checksum
	d.mutex.Unlock()
	if checksum == "" {
		sum := sha256.Sum256(archive)
		checksum = hex.EncodeToString(sum[:])
	}

	if broken {
		// A body shorter than its stated length ends the download as a dropped connection does.
		w.Header().Set("Content-Length", "1000000")
		w.Write([]byte("cut short"))
		return
	}

	switch r.URL.Path {
	case "/delivery":
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(config.DeliveryConfig{
			DefaultSubscriptionURL: d.server.URL + "/subscription",
			SingBoxLicenseFile:     d.server.URL + "/license",
			SingBoxZipURL:          d.server.URL + "/archive",
			SingBoxZipSHA256:       checksum,
			SingBoxVersion:         version,
			InArchiveExecPath:      path,
		})
	case "/license":
		w.Write([]byte("the license"))
	case "/archive":
		if silent {
			<-r.Context().Done()
			return
		}
		if stall {
			w.Write(archive[:len(archive)/2])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		w.Write(archive)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (d *deliveryServer) set(change func(*deliveryServer)) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	change(d)
}

func (d *deliveryServer) count(path string) int {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return d.hits[path]
}

func zipOf(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	file, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	file.Write(content)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

// standIn is a program that answers "version" the way a working sing-box does:
// the test program itself, see TestMain.
func standIn(t *testing.T) []byte {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return program
}

var notAProgram = []byte("this is the first third of a sing-box.exe")

// hurry shortens the installer's waits for the length of a test, except the one
// for a download that stands still, which a slow disk would exceed.
func hurry(t *testing.T) {
	t.Helper()
	delays, limit, pause, presence := retryDelays, missingRetryLimit, tryOutPause, presenceInterval
	retryDelays = make([]time.Duration, 1000)
	for i := range retryDelays {
		retryDelays[i] = 20 * time.Millisecond
	}
	missingRetryLimit = 20 * time.Millisecond
	tryOutPause = time.Millisecond
	presenceInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		retryDelays, missingRetryLimit, tryOutPause, presenceInterval = delays, limit, pause, presence
	})
}

func stallAfter(t *testing.T, limit time.Duration) {
	t.Helper()
	before := stallTimeout
	stallTimeout = limit
	t.Cleanup(func() { stallTimeout = before })
}

func (r *rig) mark(name string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.controller.dataDir, name), nil, 0644); err != nil {
		r.t.Fatal(err)
	}
}

// newInstallerRig is a rig whose sing-box is what installed holds; nil means none.
func newInstallerRig(t *testing.T, installed []byte, version string) *rig {
	t.Helper()
	hurry(t)
	r := newRig(t)
	if installed != nil {
		if err := os.WriteFile(r.controller.singBoxPath(), installed, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if version != "" {
		if err := r.controller.fetcher.UpdateSingBoxVersion(version); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r *rig) runInstaller() {
	r.runInBackground(r.controller.KeepSingBoxInstalled)
}

// runInBackground runs work as go-sing does, until the test ends.
func (r *rig) runInBackground(work func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		work()
	}()
	r.t.Cleanup(func() {
		r.controller.cancel()
		<-done
	})
}

func (r *rig) waitInstalled(version string) {
	r.t.Helper()
	eventually(r.t, "sing-box "+version+" should be installed", func() bool {
		settings, err := r.controller.fetcher.LoadAppConfig()
		return err == nil && settings.CurrentSingBoxVersion == version && r.controller.Status().SingBox == Installed
	})
}

func (r *rig) dataFiles() string {
	entries, _ := os.ReadDir(r.controller.dataDir)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, " ")
}

func (r *rig) installedIs(content []byte) bool {
	installed, err := os.ReadFile(r.controller.singBoxPath())
	return err == nil && bytes.Equal(installed, content)
}

// sameSingBoxFile tells whether sing-box.exe is still the file it is now: two
// builds with the same bytes differ as files.
func (r *rig) sameSingBoxFile() func() bool {
	r.t.Helper()
	before, err := identityOf(r.controller.singBoxPath())
	if err != nil {
		r.t.Fatal(err)
	}
	return func() bool {
		now, err := identityOf(r.controller.singBoxPath())
		return err == nil && os.SameFile(before, now)
	}
}

// identityOf asks an open file: on Windows, what os.Stat returns looks the file up by its name only when it is compared.
func identityOf(path string) (os.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

// takeAway removes a program as a virus scanner might; Windows keeps the file of a program that has just ended for a moment longer.
func takeAway(t *testing.T, path string) {
	t.Helper()
	eventually(t, filepath.Base(path)+" should let itself be removed", func() bool { return os.Remove(path) == nil })
}

func TestMissingSingBoxIsDownloaded(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	r := newInstallerRig(t, nil, "")
	if status := r.controller.Status(); status.SingBox != Installed {
		// newRig says Installed; the installer must find out for itself.
		t.Fatalf("the rig starts with availability %v", status.SingBox)
	}
	r.controller.singBox = Checking

	r.runInstaller()
	r.waitInstalled("1.0")

	if !r.installedIs(program) {
		t.Errorf("sing-box.exe is not the program from the archive")
	}
	if license, _ := os.ReadFile(filepath.Join(r.controller.dataDir, licenseName)); string(license) != "the license" {
		t.Errorf("the license file holds %q", license)
	}
	if files := r.dataFiles(); strings.Contains(files, ".tmp") || strings.Contains(files, archiveName) || strings.Contains(files, newSingBoxName) {
		t.Errorf("the download left files behind: %s", files)
	}
	if r.log.count("sing-box download and extraction completed") != 1 || strings.Contains(strings.ToLower(r.log.all()), "error") {
		t.Errorf("the log of a download that went well:\n%s", r.log.all())
	}

	time.Sleep(100 * time.Millisecond)
	if d.count("/delivery") != 1 || d.count("/archive") != 1 {
		t.Errorf("after a success the delivery config was fetched %d times and the archive %d times, want once each",
			d.count("/delivery"), d.count("/archive"))
	}
}

func TestInstalledVersionIsNotDownloadedAgain(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	r := newInstallerRig(t, program, "1.0")

	r.runInstaller()
	eventually(t, "the delivery config should be fetched", func() bool { return d.count("/delivery") == 1 })
	time.Sleep(100 * time.Millisecond)
	if d.count("/archive") != 0 || d.count("/license") != 0 {
		t.Errorf("the installed version was downloaded again")
	}
	if r.controller.Status().SingBox != Installed {
		t.Errorf("a sing-box that runs is not counted as installed")
	}
}

func TestSingBoxThatDoesNotRunIsReplaced(t *testing.T) {
	program := standIn(t)
	newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	// The version is on record although the file is not whole, as after a crash while unpacking.
	r := newInstallerRig(t, notAProgram, "1.0")

	r.runInstaller()
	eventually(t, "the damaged sing-box.exe should be replaced", func() bool { return r.installedIs(program) })
	r.waitInstalled("1.0")
	if r.log.count("does not run") != 1 {
		t.Errorf("the log does not say why sing-box was downloaded again:\n%s", r.log.all())
	}
}

func TestUpdateWaitsUntilTheVPNIsStopped(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "2.0", zipOf(t, inArchivePath, program))
	r := newInstallerRig(t, program, "1.0")
	untouched := r.sameSingBoxFile()
	const note = "will be installed when the VPN is stopped"

	r.startAndRun()
	r.runInstaller()
	eventually(t, "the new build should be fetched and wait for the VPN to stop", func() bool {
		return r.controller.pendingBuild() != nil && r.log.count(note) == 1
	})
	if !untouched() {
		t.Fatalf("sing-box.exe was replaced while the VPN was running")
	}
	if settings, _ := r.controller.fetcher.LoadAppConfig(); settings.CurrentSingBoxVersion != "1.0" {
		t.Errorf("version %s is on record before it is installed", settings.CurrentSingBoxVersion)
	}

	// Another look while the VPN still runs must not fetch anything again, nor repeat the note.
	r.controller.wakeInstaller()
	time.Sleep(100 * time.Millisecond)
	if d.count("/archive") != 1 || r.log.count(note) != 1 || !untouched() {
		t.Errorf("while the update waited, the archive was fetched %d times and the note logged %d times",
			d.count("/archive"), r.log.count(note))
	}

	r.controller.StopVPN()
	r.session.send(supervisor.MsgExited, "0")
	r.waitFor(Stopped)
	eventually(t, "the new build should be installed once the VPN has stopped", func() bool { return !untouched() })
	r.waitInstalled("2.0")
	if d.count("/archive") != 1 {
		t.Errorf("the archive was fetched %d times, want once", d.count("/archive"))
	}
}

func TestDeliveryOutage(t *testing.T) {
	program := standIn(t)

	t.Run("with sing-box installed", func(t *testing.T) {
		d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
		d.set(func(d *deliveryServer) { d.down = true })
		r := newInstallerRig(t, program, "1.0")
		r.runInstaller()

		eventually(t, "the delivery config should be asked for again and again", func() bool { return d.count("/delivery") >= 5 })
		if r.log.count("Could not fetch delivery config") != 1 || r.log.count("Using existing local sing-box installation") != 1 {
			t.Errorf("an outage should be logged once; the log:\n%s", r.log.all())
		}
		if r.controller.Status().SingBox != Installed {
			t.Errorf("the outage made the installed sing-box unavailable")
		}
	})

	t.Run("on a first run", func(t *testing.T) {
		d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
		d.set(func(d *deliveryServer) { d.down = true })
		r := newInstallerRig(t, nil, "")
		r.runInstaller()

		eventually(t, "the delivery config should be asked for again and again", func() bool { return d.count("/delivery") >= 5 })
		if r.log.count("Could not fetch delivery config") != 1 || r.log.count("No local sing-box found") != 1 {
			t.Errorf("an outage should be logged once; the log:\n%s", r.log.all())
		}
		if r.controller.Status().SingBox != Missing {
			t.Errorf("availability is %v, want Missing", r.controller.Status().SingBox)
		}

		d.set(func(d *deliveryServer) { d.down = false })
		r.waitInstalled("1.0")
	})
}

func TestArchiveThatIsOfNoUse(t *testing.T) {
	program := standIn(t)
	cases := map[string]struct {
		archive  []byte
		logged   string
		breaks   map[string]int
		checksum string
	}{
		"sing-box.exe is not where the delivery config says": {zipOf(t, "elsewhere/sing-box.exe", program), "not found in the archive", nil, ""},
		"sing-box.exe does not run":                          {zipOf(t, inArchivePath, notAProgram), "trying out the downloaded sing-box.exe", nil, ""},
		"the licence breaks off once first":                  {zipOf(t, "elsewhere/sing-box.exe", program), "not found in the archive", map[string]int{"/license": 1}, ""},
		"the archive breaks off twice first":                 {zipOf(t, "elsewhere/sing-box.exe", program), "not found in the archive", map[string]int{"/archive": 2}, ""},
		// As when a new version is named with the SHA-256 of the one before.
		"the archive is not the one that the delivery config names": {zipOf(t, inArchivePath, program), "SHA-256", nil, strings.Repeat("0", 64)},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			d := newDeliveryServer(t, "1.0", test.archive)
			d.set(func(d *deliveryServer) { d.breaks, d.checksum = maps.Clone(test.breaks), test.checksum })
			r := newInstallerRig(t, nil, "")
			r.runInstaller()

			eventually(t, "the installer should say what is wrong with the archive", func() bool { return r.log.count(test.logged) > 0 })
			// A fetch that broke off, as of a file that a virus scanner holds, is rightly made again, but not one of an archive that has been looked into.
			fetched, asked := d.count("/archive"), d.count("/delivery")
			eventually(t, "the installer should come back to the delivery config", func() bool { return d.count("/delivery") >= asked+5 })
			if again := d.count("/archive") - fetched; again != 0 {
				t.Errorf("an archive that is of no use was fetched %d more times; the log:\n%s", again, r.log.all())
			}
			if r.log.count(test.logged) != 1 {
				t.Errorf("want one line with %q; the log:\n%s", test.logged, r.log.all())
			}
			if _, err := os.Stat(r.controller.singBoxPath()); err == nil || r.controller.Status().SingBox != Missing {
				t.Errorf("a sing-box.exe is in place although the archive had none that runs")
			}
			if settings, _ := r.controller.fetcher.LoadAppConfig(); settings.CurrentSingBoxVersion != "" {
				t.Errorf("version %s is on record although nothing was installed", settings.CurrentSingBoxVersion)
			}

			// A delivery config that changes is a reason to fetch again.
			d.set(func(d *deliveryServer) {
				d.version, d.archive, d.checksum = "1.1", zipOf(t, inArchivePath, program), ""
			})
			r.waitInstalled("1.1")
		})
	}
}

func TestDownloadThatBreaksOffIsRetried(t *testing.T) {
	program := standIn(t)
	whole := zipOf(t, inArchivePath, program)

	t.Run("an archive that is cut short", func(t *testing.T) {
		d := newDeliveryServer(t, "1.0", whole[:len(whole)/2])
		r := newInstallerRig(t, nil, "")
		r.runInstaller()

		eventually(t, "a broken archive should be fetched again", func() bool { return d.count("/archive") >= 3 })
		if _, err := os.Stat(r.controller.singBoxPath()); err == nil {
			t.Errorf("a sing-box.exe is in place although no whole archive has arrived")
		}
		d.set(func(d *deliveryServer) { d.archive = whole })
		r.waitInstalled("1.0")
	})

	t.Run("a server that stops sending", func(t *testing.T) {
		d := newDeliveryServer(t, "1.0", whole)
		d.set(func(d *deliveryServer) { d.stall = true })
		r := newInstallerRig(t, nil, "")
		stallAfter(t, 200*time.Millisecond)
		r.runInstaller()

		eventually(t, "a stalled download should be given up and tried again", func() bool { return d.count("/archive") >= 2 })
		if r.log.count("the server sent nothing for") != 1 {
			t.Errorf("want one line about the stalled download; the log:\n%s", r.log.all())
		}
		d.set(func(d *deliveryServer) { d.stall = false })
		r.waitInstalled("1.0")
	})
}

func TestInstallerStopsAtShutdown(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	d.set(func(d *deliveryServer) { d.stall = true })
	r := newInstallerRig(t, nil, "")

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.controller.KeepSingBoxInstalled()
	}()
	eventually(t, "the download should begin", func() bool { return d.count("/archive") == 1 })
	r.controller.Shutdown()
	eventually(t, "the installer should end when go-sing shuts down", func() bool { return isClosed(done) })
	if lower := strings.ToLower(r.log.all()); strings.Contains(lower, "error") || strings.Contains(lower, "does not run") {
		t.Errorf("quitting during a download is logged as a failure:\n%s", r.log.all())
	}
	if files := r.dataFiles(); strings.Contains(files, ".tmp") {
		t.Errorf("the abandoned download left files behind: %s", files)
	}
}

func TestLeftoversOfAnEarlierRunAreCleared(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	r := newInstallerRig(t, program, "1.0")
	leftovers := []string{newSingBoxName, archiveName, archiveName + ".tmp", licenseName + ".tmp"}
	for _, name := range leftovers {
		r.mark(name)
	}

	r.runInstaller()
	eventually(t, "the delivery config should be fetched", func() bool { return d.count("/delivery") == 1 })
	for _, name := range leftovers {
		if _, err := os.Stat(filepath.Join(r.controller.dataDir, name)); err == nil {
			t.Errorf("%s of an earlier run is still there", name)
		}
	}
}

func TestSingBoxThatVanishesIsFetchedAgain(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	r := newInstallerRig(t, program, "1.0")
	r.runInstaller()
	eventually(t, "the delivery config should be fetched", func() bool { return d.count("/delivery") == 1 })

	d.set(func(d *deliveryServer) { d.down = true })
	takeAway(t, r.controller.singBoxPath())
	eventually(t, "a sing-box.exe that is gone should not count as installed", func() bool {
		return r.controller.Status().SingBox == Missing
	})
	if err := r.controller.StartVPN(); err == nil {
		t.Errorf("Start was accepted although sing-box.exe is gone")
	}

	d.set(func(d *deliveryServer) { d.down = false })
	eventually(t, "sing-box.exe should be fetched again", func() bool {
		return r.installedIs(program) && r.controller.Status().SingBox == Installed
	})
	if d.count("/archive") != 1 {
		t.Errorf("the archive was fetched %d times, want once", d.count("/archive"))
	}
}

func TestWaitingBuildIsInstalledAtShutdown(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "2.0", zipOf(t, inArchivePath, program))
	r := newInstallerRig(t, program, "1.0")
	untouched := r.sameSingBoxFile()

	r.startAndRun()
	r.runInstaller()
	eventually(t, "the new build should wait for the VPN to stop", func() bool { return r.controller.pendingBuild() != nil })

	done := make(chan struct{})
	go func() {
		r.controller.Shutdown()
		close(done)
	}()
	eventually(t, "Shutdown should ask the supervisor to stop sing-box", func() bool { return isClosed(r.session.stopped) })
	r.session.send(supervisor.MsgExited, "0")
	eventually(t, "Shutdown should return", func() bool { return isClosed(done) })

	if untouched() {
		t.Errorf("the build that waited was not installed; the next go-sing would fetch it again")
	}
	if settings, _ := r.controller.fetcher.LoadAppConfig(); settings.CurrentSingBoxVersion != "2.0" {
		t.Errorf("version %s is on record, want 2.0", settings.CurrentSingBoxVersion)
	}
	if files := r.dataFiles(); strings.Contains(files, newSingBoxName) {
		t.Errorf("the build still waits after Shutdown: %s", files)
	}
	if d.count("/archive") != 1 {
		t.Errorf("the archive was fetched %d times, want once", d.count("/archive"))
	}
}

func TestWaitingBuildThatVanishesIsFetchedAgain(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "2.0", zipOf(t, inArchivePath, program))
	r := newInstallerRig(t, program, "1.0")

	r.startAndRun()
	r.runInstaller()
	eventually(t, "the new build should wait for the VPN to stop", func() bool { return r.controller.pendingBuild() != nil })
	takeAway(t, filepath.Join(r.controller.dataDir, newSingBoxName))

	r.controller.StopVPN()
	r.session.send(supervisor.MsgExited, "0")
	r.waitFor(Stopped)
	r.waitInstalled("2.0")
	if d.count("/archive") != 2 {
		t.Errorf("the archive was fetched %d times, want a second time for the build that was lost", d.count("/archive"))
	}
	if r.log.count("the downloaded file is gone") != 1 {
		t.Errorf("want one line about the lost build; the log:\n%s", r.log.all())
	}
}

func TestSingBoxThatAScannerHolds(t *testing.T) {
	program := standIn(t)

	t.Run("for a moment", func(t *testing.T) {
		newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
		r := newInstallerRig(t, program, "1.0")
		r.mark(failOnceMark)
		r.controller.singBox = Checking

		r.runInstaller()
		eventually(t, "sing-box should count as installed", func() bool { return r.controller.Status().SingBox == Installed })
		if r.log.count("does not run") != 0 {
			t.Errorf("one failed try was taken for a damaged file:\n%s", r.log.all())
		}
	})

	t.Run("for longer, while the delivery server is down", func(t *testing.T) {
		d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
		d.set(func(d *deliveryServer) { d.down = true })
		r := newInstallerRig(t, program, "1.0")
		r.mark(failMark)
		r.controller.singBox = Checking

		r.runInstaller()
		eventually(t, "a sing-box that does not run should not be offered", func() bool {
			return r.controller.Status().SingBox == Missing && r.log.count("does not run") == 1
		})
		if err := os.Remove(filepath.Join(r.controller.dataDir, failMark)); err != nil {
			t.Fatal(err)
		}
		eventually(t, "sing-box should count as installed once it runs", func() bool {
			return r.controller.Status().SingBox == Installed
		})
		// Only a delivery server that answers lets the installer download; a sing-box that is still taken for
		// a damaged one would be.
		asked := d.count("/delivery")
		d.set(func(d *deliveryServer) { d.down = false })
		eventually(t, "the delivery config should be fetched once the server is back", func() bool { return d.count("/delivery") > asked })
		time.Sleep(100 * time.Millisecond)
		if d.count("/archive") != 0 {
			t.Errorf("the archive was fetched although the installed sing-box turned out to run:\n%s", r.log.all())
		}
	})

	t.Run("so that it answers too slowly to tell", func(t *testing.T) {
		defer func(timeout time.Duration) { tryOutTimeout = timeout }(tryOutTimeout)
		tryOutTimeout = 200 * time.Millisecond
		d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
		r := newInstallerRig(t, program, "1.0")
		r.mark(hangMark)
		r.controller.singBox = Checking

		began := time.Now()
		r.runInstaller()
		eventually(t, "the installer should have tried sing-box out", func() bool { return r.controller.Status().SingBox != Checking })
		if took := time.Since(began); took < tryOutTimeout {
			t.Fatalf("the try-out ended after %v, before its time limit of %v: the stand-in did not hang", took, tryOutTimeout)
		}
		eventually(t, "the delivery config should be fetched", func() bool { return d.count("/delivery") == 1 })
		// Give a download that should not happen the time to begin.
		time.Sleep(100 * time.Millisecond)
		if r.controller.Status().SingBox != Installed || d.count("/archive") != 0 || d.count("/license") != 0 {
			t.Errorf("a sing-box that was only slow was taken for a damaged one:\n%s", r.log.all())
		}
	})
}

func TestRetriesStayFrequentWhileSingBoxIsMissing(t *testing.T) {
	r := newRig(t)
	late := len(retryDelays) + 3
	if delay := r.controller.retryDelay(late); delay != recheckInterval {
		t.Errorf("with sing-box installed the retry after many failures comes in %v, want %v", delay, recheckInterval)
	}
	r.controller.singBox = Missing
	if delay := r.controller.retryDelay(late); delay != missingRetryLimit {
		t.Errorf("without sing-box the retry after many failures comes in %v, want %v", delay, missingRetryLimit)
	}
	if delay := r.controller.retryDelay(0); delay != retryDelays[0] {
		t.Errorf("the first retry comes in %v, want %v", delay, retryDelays[0])
	}
}

func TestDeliveryConfigIsPassedOn(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	r := newInstallerRig(t, program, "1.0")
	passedOn := make(chan *config.DeliveryConfig, 1)
	r.controller.OnDeliveryConfig(func(delivery *config.DeliveryConfig) {
		select {
		case passedOn <- delivery:
		default:
		}
	})

	r.runInstaller()
	select {
	case delivery := <-passedOn:
		if want := d.server.URL + "/subscription"; delivery.DefaultSubscriptionURL != want {
			t.Errorf("the delivery config that was passed on names the subscription %q, want %q", delivery.DefaultSubscriptionURL, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the delivery config was not passed on")
	}
}

func TestServerThatSendsNothingAtAll(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	d.set(func(d *deliveryServer) { d.silent = true })
	r := newInstallerRig(t, nil, "")
	stallAfter(t, 200*time.Millisecond)
	r.runInstaller()

	eventually(t, "a download that never begins should be given up and tried again", func() bool { return d.count("/archive") >= 2 })
	if r.log.count("the server sent nothing for") != 1 {
		t.Errorf("want one line about the silent server; the log:\n%s", r.log.all())
	}
	d.set(func(d *deliveryServer) { d.silent = false })
	r.waitInstalled("1.0")
}

func TestDownloadedFileGetsItsNameOnlyWhenWhole(t *testing.T) {
	r := newInstallerRig(t, nil, "")
	target := filepath.Join(r.controller.dataDir, licenseName)

	brokenOff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.Write([]byte("the first part"))
	}))
	defer brokenOff.Close()
	if err := r.controller.downloadFile(brokenOff.URL, target); err == nil {
		t.Errorf("a download that broke off was taken for a whole one")
	}
	if files := r.dataFiles(); strings.Contains(files, licenseName) {
		t.Errorf("the download that broke off left files behind: %s", files)
	}

	defer func(limit int64) { maxDownloadSize = limit }(maxDownloadSize)
	maxDownloadSize = 8
	tooLarge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("more than eight bytes"))
	}))
	defer tooLarge.Close()
	if err := r.controller.downloadFile(tooLarge.URL, target); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("a download beyond the size limit returned %v", err)
	}
	if files := r.dataFiles(); strings.Contains(files, licenseName) {
		t.Errorf("the download that was too large left files behind: %s", files)
	}

	maxDownloadSize = 1 << 20
	if err := r.controller.downloadFile(tooLarge.URL, target); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(target); string(content) != "more than eight bytes" {
		t.Errorf("the downloaded file holds %q", content)
	}
}

func TestArchiveThatDiffersFromItsChecksumIsNotUnpacked(t *testing.T) {
	program := standIn(t)
	archive := zipOf(t, inArchivePath, program)
	d := newDeliveryServer(t, "1.0", archive)
	d.set(func(d *deliveryServer) { d.checksum = strings.Repeat("0", 64) })
	r := newInstallerRig(t, nil, "")
	r.runInstaller()

	eventually(t, "the installer should say that the archive differs from its checksum", func() bool { return r.log.count("SHA-256") > 0 })
	if files := r.dataFiles(); strings.Contains(files, config.SingBoxExeName) || strings.Contains(files, newSingBoxName) {
		t.Errorf("the archive was unpacked although it is not the one that the delivery config names: %s", files)
	}

	// The same delivery config with the checksum written in capitals.
	sum := sha256.Sum256(archive)
	d.set(func(d *deliveryServer) { d.checksum = strings.ToUpper(hex.EncodeToString(sum[:])) })
	r.waitInstalled("1.0")
	if !r.installedIs(program) {
		t.Errorf("sing-box.exe is not the program from the archive")
	}
}

func TestLicenceThatCannotBeFetchedDoesNotStopTheInstall(t *testing.T) {
	program := standIn(t)
	d := newDeliveryServer(t, "1.0", zipOf(t, inArchivePath, program))
	d.set(func(d *deliveryServer) { d.breaks = map[string]int{"/license": 1000} })
	r := newInstallerRig(t, nil, "")
	r.controller.singBox = Checking
	r.runInstaller()

	r.waitInstalled("1.0")
	if !r.installedIs(program) {
		t.Errorf("sing-box.exe is not the program from the archive")
	}
	if r.log.count("Could not download sing-box's license") != 1 {
		t.Errorf("want one warning about the licence; the log:\n%s", r.log.all())
	}
	if d.count("/archive") != 1 {
		t.Errorf("the archive was fetched %d times, want once", d.count("/archive"))
	}
}

func TestEntryLargerThanTheLimitIsNotUnpacked(t *testing.T) {
	defer func(limit int64) { maxSingBoxSize = limit }(maxSingBoxSize)
	maxSingBoxSize = 8
	dir := t.TempDir()
	archive, target := filepath.Join(dir, archiveName), filepath.Join(dir, newSingBoxName)
	if err := os.WriteFile(archive, zipOf(t, inArchivePath, []byte("more than eight bytes")), 0644); err != nil {
		t.Fatal(err)
	}
	err := extractFile(archive, inArchivePath, target)
	var unusable errUnusable
	if !errors.As(err, &unusable) {
		t.Fatalf("unpacking a sing-box.exe beyond the limit returned %v, want an archive that is of no use", err)
	}
	if content, err := os.ReadFile(target); err == nil && len(content) > 0 {
		t.Errorf("a part of the file was unpacked: %q", content)
	}

	maxSingBoxSize = 1 << 20
	if err := extractFile(archive, inArchivePath, target); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(target); string(content) != "more than eight bytes" {
		t.Errorf("the unpacked file holds %q", content)
	}
}

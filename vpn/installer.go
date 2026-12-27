package vpn

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"go-sing/config"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	licenseName = "sing-box-license"
	archiveName = "sing-box.zip"
	// newSingBoxName must end in .exe, or Windows will not run the file to try it out.
	newSingBoxName = "sing-box.new.exe"

	recheckInterval = time.Hour
	maxSingBoxSize  = 1 << 30
	installAttempts = 20
	installPause    = 100 * time.Millisecond
)

var (
	retryDelays = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	// missingRetryLimit keeps the retries frequent while go-sing has no sing-box and is of no use.
	missingRetryLimit = time.Minute
	stallTimeout      = 60 * time.Second
	tryOutTimeout     = 30 * time.Second
	tryOutPause       = time.Second
	presenceInterval  = 5 * time.Second
	maxDownloadSize   = int64(1 << 30)
)

// build is a sing-box.exe that was downloaded and tried out, and is not in its place yet.
type build struct {
	path    string
	version string
	// announced says that the log tells already why the build is not installed.
	announced bool
}

// rejection remembers a delivery config whose archive was of no use, so that
// the retries do not fetch the same archive again.
type rejection struct {
	delivery config.DeliveryConfig
	reason   error
	at       time.Time
}

// errDelivery marks the failures to get the delivery config, which an installed
// go-sing can do without.
type errDelivery struct{ cause error }

func (e errDelivery) Error() string { return e.cause.Error() }

// errUnusable marks an archive that arrived whole and does not hold a sing-box that runs.
type errUnusable struct{ cause error }

func (e errUnusable) Error() string { return e.cause.Error() }

var (
	errNotInArchive = errors.New("not found in the archive")
	errBuildGone    = errors.New("the downloaded file is gone")
)

// KeepSingBoxInstalled returns after Shutdown.
func (c *Controller) KeepSingBoxInstalled() {
	for _, leftover := range []string{newSingBoxName, archiveName, archiveName + ".tmp", licenseName + ".tmp"} {
		os.Remove(filepath.Join(c.dataDir, leftover))
	}
	c.setAvailability(c.checkInstalled())

	failures := 0
	next := time.NewTimer(0)
	defer next.Stop()
	presence := time.NewTicker(presenceInterval)
	defer presence.Stop()
	for {
		var err error
		select {
		case <-c.ctx.Done():
			return
		case <-c.wake:
			if c.singBoxVanished() {
				err = c.refresh()
			} else if err = c.installPending(); err == nil {
				continue
			}
		case <-presence.C:
			if !c.singBoxVanished() {
				continue
			}
			err = c.refresh()
		case <-next.C:
			err = c.refresh()
		}
		switch {
		case c.ctx.Err() != nil:
			return
		case err == nil:
			failures = 0
			c.said = nil
			next.Reset(recheckInterval)
		default:
			c.reportFailure(err)
			next.Reset(c.retryDelay(failures))
			failures++
		}
	}
}

func (c *Controller) retryDelay(failures int) time.Duration {
	delay := recheckInterval
	if failures < len(retryDelays) {
		delay = retryDelays[failures]
	}
	if c.Status().SingBox != Installed && delay > missingRetryLimit {
		delay = missingRetryLimit
	}
	return delay
}

func (c *Controller) wakeInstaller() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Controller) setAvailability(availability Availability) {
	c.mutex.Lock()
	c.singBox = availability
	c.mutex.Unlock()
	c.onChange()
}

// singBoxVanished notices a sing-box.exe that was taken away while go-sing runs, as a virus scanner may do.
func (c *Controller) singBoxVanished() bool {
	if c.Status().SingBox != Installed {
		return false
	}
	if _, err := os.Stat(c.singBoxPath()); !os.IsNotExist(err) {
		return false
	}
	c.setAvailability(Missing)
	return true
}

func (c *Controller) checkInstalled() Availability {
	if _, err := os.Stat(c.singBoxPath()); err != nil {
		return Missing
	}
	if err := c.tryOut(c.singBoxPath()); err != nil {
		if c.ctx.Err() == nil {
			c.logger.Log(fmt.Sprintf("The installed %s does not run (%v)", config.SingBoxExeName, err))
		}
		return Missing
	}
	return Installed
}

// tryOut runs "sing-box version": a file that a broken download or an
// interrupted unpacking left behind fails that at once.
func (c *Controller) tryOut(exe string) error {
	err := c.runVersion(exe)
	if err == nil || c.ctx.Err() != nil {
		return err
	}
	// A virus scanner may hold the file for a moment.
	select {
	case <-time.After(tryOutPause):
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
	return c.runVersion(exe)
}

func (c *Controller) runVersion(exe string) error {
	ctx, cancel := context.WithTimeout(c.ctx, tryOutTimeout)
	defer cancel()
	err := hiddenCommand(ctx, exe, "version").Run()
	switch {
	case c.ctx.Err() != nil:
		return c.ctx.Err()
	case ctx.Err() != nil:
		// Too slow to tell is not the same as damaged.
		return nil
	}
	return err
}

// sayOnce logs a message unless the log has it since the installer last
// succeeded; the retries of an outage would repeat each of its lines.
func (c *Controller) sayOnce(message string) {
	if _, said := c.said[message]; said {
		return
	}
	if c.said == nil {
		c.said = make(map[string]struct{})
	}
	c.said[message] = struct{}{}
	c.logger.Log(message)
}

func (c *Controller) reportFailure(err error) {
	var delivery errDelivery
	if !errors.As(err, &delivery) {
		c.sayOnce("Error " + err.Error())
		return
	}
	c.sayOnce("Warning: Could not fetch delivery config: " + err.Error())
	if c.Status().SingBox == Installed {
		c.sayOnce("Using existing local sing-box installation")
	} else {
		c.sayOnce("No local sing-box found and delivery config unreachable")
	}
}

func (c *Controller) refresh() error {
	// A build that waits to be installed is the newest one known; there is nothing to fetch.
	if c.pendingBuild() != nil {
		return c.installPending()
	}
	c.tryInstalledAgain()

	delivery, err := c.fetcher.FetchDeliveryConfig(c.ctx)
	if err != nil {
		return errDelivery{err}
	}
	c.onDelivery(delivery)

	if !c.installNeeded(delivery) {
		c.rejected = nil
		return nil
	}
	if r := c.rejected; r != nil && r.delivery == *delivery && time.Since(r.at) < recheckInterval {
		return r.reason
	}
	downloaded, err := c.download(delivery)
	if err != nil {
		var unusable errUnusable
		if errors.As(err, &unusable) {
			c.rejected = &rejection{delivery: *delivery, reason: err, at: time.Now()}
		}
		return err
	}
	c.rejected = nil
	c.mutex.Lock()
	c.pending = downloaded
	c.mutex.Unlock()
	return c.installPending()
}

// tryInstalledAgain gives a sing-box.exe that did not run another chance: a virus scanner may only have held it.
func (c *Controller) tryInstalledAgain() {
	if c.Status().SingBox != Missing {
		return
	}
	if _, err := os.Stat(c.singBoxPath()); err != nil {
		return
	}
	if c.tryOut(c.singBoxPath()) == nil && c.ctx.Err() == nil {
		c.logger.Log(fmt.Sprintf("The installed %s runs after all", config.SingBoxExeName))
		c.setAvailability(Installed)
	}
}

func (c *Controller) installNeeded(delivery *config.DeliveryConfig) bool {
	if c.Status().SingBox != Installed {
		c.sayOnce(fmt.Sprintf("%s not found, will download...", config.SingBoxExeName))
		return true
	}
	appConfig, err := c.fetcher.LoadAppConfig()
	if err != nil {
		c.sayOnce(fmt.Sprintf("Error checking version: %v", err))
		return false
	}
	if appConfig.CurrentSingBoxVersion != delivery.SingBoxVersion {
		c.sayOnce("sing-box version mismatch detected, updating...")
		return true
	}
	return false
}

func (c *Controller) download(delivery *config.DeliveryConfig) (*build, error) {
	if err := os.MkdirAll(c.dataDir, 0755); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}

	c.sayOnce("Starting sing-box download...")

	c.sayOnce("Downloading license file...")
	if err := c.downloadFile(delivery.SingBoxLicenseFile, filepath.Join(c.dataDir, licenseName)); err != nil {
		return nil, fmt.Errorf("downloading license: %w", err)
	}

	c.sayOnce("Downloading sing-box.zip...")
	archive := filepath.Join(c.dataDir, archiveName)
	defer os.Remove(archive)
	if err := c.downloadFile(delivery.SingBoxZipURL, archive); err != nil {
		return nil, fmt.Errorf("downloading zip: %w", err)
	}

	c.sayOnce("Extracting sing-box.zip...")
	downloaded := &build{path: filepath.Join(c.dataDir, newSingBoxName), version: delivery.SingBoxVersion}
	if err := extractFile(archive, delivery.InArchiveExecPath, downloaded.path); err != nil {
		os.Remove(downloaded.path)
		err = fmt.Errorf("extracting zip: %w", err)
		if errors.Is(err, errNotInArchive) {
			return nil, errUnusable{err}
		}
		return nil, err
	}
	if err := c.tryOut(downloaded.path); err != nil {
		os.Remove(downloaded.path)
		return nil, errUnusable{fmt.Errorf("trying out the downloaded %s: %w", config.SingBoxExeName, err)}
	}
	return downloaded, nil
}

type progressReader struct {
	source  io.Reader
	stalled *time.Timer
}

func (p *progressReader) Read(buffer []byte) (int, error) {
	n, err := p.source.Read(buffer)
	if n > 0 {
		p.stalled.Reset(stallTimeout)
	}
	return n, err
}

// downloadFile gives the file its name only when all of it has arrived.
func (c *Controller) downloadFile(url, path string) error {
	if url == "" {
		return errors.New("the delivery config names no address for it")
	}
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	stalled := time.AfterFunc(stallTimeout, cancel)
	defer stalled.Stop()

	err := c.downloadTo(ctx, url, path+".tmp", stalled)
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		os.Remove(path + ".tmp")
		if ctx.Err() != nil && c.ctx.Err() == nil {
			return fmt.Errorf("the server sent nothing for %v", stallTimeout)
		}
	}
	return err
}

func (c *Controller) downloadTo(ctx context.Context, url, path string, stalled *time.Timer) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, resp.Status)
	}

	file, err := os.Create(path)
	if err != nil {
		return err
	}
	written, err := io.Copy(file, io.LimitReader(&progressReader{source: resp.Body, stalled: stalled}, maxDownloadSize+1))
	if err == nil && written > maxDownloadSize {
		err = fmt.Errorf("the server sent more than %d MB", maxDownloadSize>>20)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

func extractFile(archive, name, target string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer reader.Close()

	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		source, err := file.Open()
		if err != nil {
			return err
		}
		defer source.Close()

		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(source, maxSingBoxSize))
		if err == nil {
			err = out.Sync()
		}
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		return err
	}
	return fmt.Errorf("%s %w", name, errNotInArchive)
}

func (c *Controller) pendingBuild() *build {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.pending
}

// installPending leaves the build waiting while the VPN runs: Windows does not let a running program's file be replaced.
func (c *Controller) installPending() error {
	return c.install(c.ctx)
}

// installWaitingBuild is for Shutdown: the next go-sing would fetch a build that is left waiting all over again.
func (c *Controller) installWaitingBuild() {
	c.install(context.Background())
}

func (c *Controller) install(ctx context.Context) error {
	var err error
	for attempt := 0; attempt < installAttempts; attempt++ {
		if attempt > 0 {
			// Windows keeps the file of a program that has just ended for a moment longer.
			select {
			case <-time.After(installPause):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		var installed *build
		if installed, err = c.replaceSingBox(); errors.Is(err, errBuildGone) {
			break
		} else if err != nil {
			continue
		}
		if installed != nil {
			if err := c.fetcher.UpdateSingBoxVersion(installed.version); err != nil {
				c.logger.Log(fmt.Sprintf("Warning: Could not update version in config: %v", err))
			}
			c.logger.Log("sing-box download and extraction completed")
			c.onChange()
		}
		return nil
	}
	return fmt.Errorf("installing %s: %w", config.SingBoxExeName, err)
}

// replaceSingBox returns nil when there is no build to install or the VPN is in the way.
func (c *Controller) replaceSingBox() (*build, error) {
	c.mutex.Lock()
	downloaded := c.pending
	if downloaded == nil {
		c.mutex.Unlock()
		return nil, nil
	}
	if c.state != Stopped {
		announce := !downloaded.announced
		downloaded.announced = true
		c.mutex.Unlock()
		if announce {
			c.logger.Log("The new sing-box will be installed when the VPN is stopped")
		}
		return nil, nil
	}
	// The mutex is held so that no session can start between the check and the rename.
	err := os.Rename(downloaded.path, c.singBoxPath())
	if err == nil {
		c.pending = nil
		c.singBox = Installed
	} else if _, gone := os.Stat(downloaded.path); os.IsNotExist(gone) {
		// With the build forgotten, the installer fetches it again.
		c.pending = nil
		err = errBuildGone
	}
	c.mutex.Unlock()
	if err != nil {
		return nil, err
	}
	return downloaded, nil
}

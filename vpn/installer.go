package vpn

import (
	"context"
	"errors"
	"fmt"
	"go-sing/config"
	"os"
	"path/filepath"
	"time"
)

const recheckInterval = time.Hour

var (
	retryDelays = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	// missingRetryLimit keeps the retries frequent while go-sing has no sing-box and is of no use.
	missingRetryLimit = time.Minute
	tryOutTimeout     = 30 * time.Second
	tryOutPause       = time.Second
	presenceInterval  = 5 * time.Second
)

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

// KeepSingBoxInstalled returns after Shutdown.
func (c *Controller) KeepSingBoxInstalled() {
	if c.dataErr != nil {
		c.logger.Log(fmt.Sprintf("Error: go-sing cannot keep sing-box and its config in its folder (%v). "+
			"Move go-sing.exe to a folder that you can write to, and start it again.", c.dataErr))
		c.setAvailability(NoDataFolder)
		<-c.ctx.Done()
		return
	}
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

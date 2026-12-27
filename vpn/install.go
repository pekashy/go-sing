package vpn

import (
	"context"
	"errors"
	"fmt"
	"go-sing/config"
	"os"
	"time"
)

const (
	installAttempts = 20
	installPause    = 100 * time.Millisecond
)

// build is a sing-box.exe that was downloaded and tried out, and is not in its place yet.
type build struct {
	path    string
	version string
	// announced says that the log tells already why the build is not installed.
	announced bool
}

var errBuildGone = errors.New("the downloaded file is gone")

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

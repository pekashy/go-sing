package vpn

import (
	"context"
	"errors"
	"fmt"
	"go-sing/config"
	"go-sing/internal/supervisor"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Logger interface {
	Log(message string)
	SingBoxLog(line string)
}

type State int

const (
	Stopped State = iota
	// Starting lasts from the press of Start until sing-box says that it is up.
	Starting
	Running
	Stopping
)

type Availability int

const (
	// Checking is the time before go-sing has looked at its sing-box.exe.
	Checking Availability = iota
	Missing
	Installed
)

type Status struct {
	State   State
	SingBox Availability
}

var (
	// readyGrace is how long sing-box may run without saying that it started
	// before go-sing stops waiting for that line; a quiet log level hides it.
	// It outlasts the 15 seconds after which sing-box gives up on a network
	// device that Windows refuses, which the supervisor then starts again.
	readyGrace = 20 * time.Second
	// shutdownGrace covers the supervisor's own patience with sing-box and a margin.
	shutdownGrace = 12 * time.Second
)

// session is what the controller needs of supervisor.Session, so that a test can stand in for the supervisor.
type session interface {
	Events() <-chan supervisor.Event
	Stop()
	Close()
}

type Controller struct {
	logger  Logger
	fetcher *config.Fetcher
	dataDir string
	ctx     context.Context
	cancel  context.CancelFunc
	launch  func(ctx context.Context) (session, error)

	mutex   sync.Mutex
	state   State
	singBox Availability
	session session
	// giveUpLaunch ends the wait for a supervisor that has not reported in yet.
	giveUpLaunch context.CancelFunc
	// ended is closed when the session that is under way is over.
	ended chan struct{}
	// pending is a downloaded sing-box that waits for the VPN to stop.
	pending    *build
	onChange   func()
	onDelivery func(*config.DeliveryConfig)
	// wake makes the installer look again without waiting for its next turn.
	wake chan struct{}
	// said and rejected belong to the installer's goroutine.
	said     map[string]struct{}
	rejected *rejection
}

func NewController(logger Logger, fetcher *config.Fetcher) *Controller {
	// A fetcher that cannot name the folder says why whenever it is asked to read or write.
	dataDir, _ := fetcher.DataDir()
	ctx, cancel := context.WithCancel(context.Background())

	return &Controller{
		logger:     logger,
		fetcher:    fetcher,
		dataDir:    dataDir,
		ctx:        ctx,
		cancel:     cancel,
		launch:     launchSupervisor,
		onChange:   func() {},
		onDelivery: func(*config.DeliveryConfig) {},
		wake:       make(chan struct{}, 1),
	}
}

// OnChange names the function to call whenever Status would return something new.
func (c *Controller) OnChange(onChange func()) {
	c.onChange = onChange
}

func (c *Controller) OnDeliveryConfig(onDelivery func(*config.DeliveryConfig)) {
	c.onDelivery = onDelivery
}

func (c *Controller) Status() Status {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return Status{State: c.state, SingBox: c.singBox}
}

func (c *Controller) configPath() string {
	return filepath.Join(c.dataDir, config.SingBoxConfigFile)
}

func (c *Controller) singBoxPath() string {
	return filepath.Join(c.dataDir, config.SingBoxExeName)
}

// StartVPN returns at once; how the session fares is logged and shows in Status.
func (c *Controller) StartVPN() error {
	c.mutex.Lock()
	if c.state != Stopped || c.ctx.Err() != nil {
		c.mutex.Unlock()
		return nil
	}
	if c.singBox != Installed {
		c.mutex.Unlock()
		return fmt.Errorf("%s is not available", config.SingBoxExeName)
	}
	if _, err := os.Stat(c.configPath()); err != nil {
		c.mutex.Unlock()
		return fmt.Errorf("%s not found - please update configuration first", config.SingBoxConfigFile)
	}
	c.state = Starting
	ended := make(chan struct{})
	c.ended = ended
	launching, giveUp := context.WithCancel(c.ctx)
	c.giveUpLaunch = giveUp
	c.mutex.Unlock()

	c.logger.Log("Starting VPN connection...")
	c.onChange()
	go func() {
		defer giveUp()
		c.runSession(launching, ended)
	}()
	return nil
}

func (c *Controller) StopVPN() {
	c.mutex.Lock()
	if c.state != Starting && c.state != Running {
		c.mutex.Unlock()
		return
	}
	c.state = Stopping
	current, giveUp := c.session, c.giveUpLaunch
	c.mutex.Unlock()

	c.logger.Log("Stopping VPN connection...")
	c.onChange()
	if current != nil {
		current.Stop()
	} else {
		// The supervisor is still on its way, and may wait for the user to answer Windows' prompt.
		giveUp()
	}
}

// Shutdown waits until sing-box is gone, within limits.
func (c *Controller) Shutdown() {
	c.cancel()
	c.StopVPN()

	c.mutex.Lock()
	ended, over := c.ended, c.state == Stopped
	c.mutex.Unlock()
	if !over {
		select {
		case <-ended:
		case <-time.After(shutdownGrace):
			c.mutex.Lock()
			current := c.session
			c.mutex.Unlock()
			// A supervisor that lost its connection ends sing-box by itself.
			if current != nil {
				current.Close()
			}
			return
		}
	}
	c.installWaitingBuild()
}

func (c *Controller) runSession(launching context.Context, ended chan struct{}) {
	outcome := c.superviseSession(launching)

	c.mutex.Lock()
	c.state = Stopped
	c.session = nil
	c.mutex.Unlock()

	if outcome != "" {
		c.logger.Log(outcome)
	}
	close(ended)
	c.onChange()
	c.wakeInstaller()
}

func (c *Controller) superviseSession(launching context.Context) (outcomeForUser string) {
	if !isElevated() {
		c.logger.Log("Admin privileges required, launching sing-box with elevation...")
	}
	current, err := c.launch(launching)
	if err != nil {
		switch {
		case c.ctx.Err() != nil:
			return ""
		case launching.Err() != nil:
			return "VPN connection stopped"
		}
		return "Error starting VPN: " + err.Error()
	}
	defer current.Close()

	c.mutex.Lock()
	c.session = current
	stopping := c.state == Stopping
	c.mutex.Unlock()
	if stopping {
		current.Stop()
	}

	var notReady <-chan time.Time
	for {
		select {
		case event := <-current.Events():
			switch event.Kind {
			case supervisor.MsgStarted:
				notReady = time.After(readyGrace)
			case supervisor.MsgRestarting:
				notReady = nil
				c.becomeStarting()
			case supervisor.MsgLog:
				c.logger.SingBoxLog(event.Text)
				if strings.Contains(event.Text, supervisor.StartedLine) && c.becomeRunning() {
					notReady = nil
					c.logger.Log("VPN connection established")
				}
			case supervisor.MsgError:
				return "Error starting VPN: " + event.Text
			case supervisor.MsgExited:
				return c.exitMessage("sing-box exited with code " + event.Text)
			default:
				return c.exitMessage("the process that runs sing-box is gone")
			}
		case <-notReady:
			notReady = nil
			if c.becomeRunning() {
				c.logger.Log("sing-box is running, but it has not said that it started; its messages above may tell why")
			}
		}
	}
}

func (c *Controller) becomeStarting() {
	c.mutex.Lock()
	running := c.state == Running
	if running {
		c.state = Starting
	}
	c.mutex.Unlock()
	if running {
		c.onChange()
	}
}

func (c *Controller) becomeRunning() bool {
	c.mutex.Lock()
	starting := c.state == Starting
	if starting {
		c.state = Running
	}
	c.mutex.Unlock()
	if starting {
		c.onChange()
	}
	return starting
}

func (c *Controller) exitMessage(how string) string {
	c.mutex.Lock()
	state := c.state
	c.mutex.Unlock()
	switch state {
	case Stopping:
		return "VPN connection stopped"
	case Starting:
		return "Error starting VPN: " + how
	default:
		return "VPN connection lost: " + how
	}
}

var errNotWindows = errors.New("sing-box is run on Windows only")

package ui

import (
	"go-sing/config"
	"go-sing/vpn"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
	"fyne.io/systray"
)

// exitGrace is how long the toolkit gets to end by itself once go-sing is done.
const exitGrace = 3 * time.Second

type App struct {
	fyneApp       fyne.App
	window        fyne.Window
	icon          fyne.Resource
	urlEntry      *widget.Entry
	configText    *lineView
	startBtn      *widget.Button
	stopBtn       *widget.Button
	logsText      *lineView
	logsScroll    *container.Scroll
	logs          logBook
	configBuffer  string
	configFetcher *config.Fetcher
	vpnController *vpn.Controller
	configWatcher *config.Watcher
	desk          desktop.App
	trayMenu      *fyne.Menu
	trayStartItem *fyne.MenuItem
	trayStopItem  *fyne.MenuItem
	// trayIconOn shows a connected VPN in the notification area, trayIconOff one that is not.
	trayIconOn    fyne.Resource
	trayIconOff   fyne.Resource
	trayConnected bool
	trayTooltip   string
	hidden        bool
	// closing tells the background goroutines that the window is going away.
	closing  atomic.Bool
	quitOnce sync.Once
	shutOnce sync.Once
	// refusedDefault logs once that the default subscription waits for a damaged settings file; the delivery config
	// is looked at every hour.
	refusedDefault sync.Once
	// letNextStart frees the way for a go-sing that is started while this one ends.
	letNextStart func()
}

func NewApp(configFetcher *config.Fetcher, icon fyne.Resource) *App {
	return &App{
		configFetcher: configFetcher,
		icon:          icon,
	}
}

func (a *App) SetVPNController(vpnController *vpn.Controller) {
	a.vpnController = vpnController
}

// Every value on calls brings the window back, as a second start of go-sing asks for.
func (a *App) Run(calls <-chan struct{}, letNextStart func()) {
	a.letNextStart = letNextStart
	a.setupUI()
	go a.vpnController.LookAfterSingBox()
	go a.watchConfigFile()
	go func() {
		for range calls {
			a.onUI(a.showWindow)
		}
	}()

	a.fyneApp.Run()

	// Whatever ended the toolkit without handleQuit must not leave the VPN up.
	a.closing.Store(true)
	a.shutOnce.Do(a.shutDown)
}

// onUI runs f on the thread that owns the window, which is the only one allowed
// to touch a widget.
func (a *App) onUI(f func()) {
	if a.closing.Load() {
		return
	}
	fyne.Do(func() {
		if !a.closing.Load() {
			f()
		}
	})
}

// handleQuit ends go-sing once the VPN is down; a sing-box left running would
// keep the PC's traffic in a tunnel that nothing shows.
func (a *App) handleQuit() {
	a.quitOnce.Do(func() {
		a.Log("Shutting down application...")
		go func() {
			a.shutOnce.Do(a.shutDown)
			fyne.Do(a.fyneApp.Quit)
			// The toolkit's own shutdown can hang, which would leave a go-sing without a window behind.
			time.Sleep(exitGrace)
			os.Exit(0)
		}()
	})
}

func (a *App) shutDown() {
	a.configWatcher.Stop()
	a.vpnController.Shutdown()
	// Whoever opens go-sing again once this window is gone must get a new one.
	a.letNextStart()
	a.closing.Store(true)
	if a.trayMenu != nil {
		// The toolkit leaves its icon in the notification area unless the window has the focus.
		systray.Quit()
	}
}

package ui

import (
	"encoding/json"
	"go-sing/config"
	"go-sing/vpn"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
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
	configText    *widget.RichText
	startBtn      *widget.Button
	stopBtn       *widget.Button
	logsText      *widget.RichText
	logsScroll    *container.Scroll
	logs          logBook
	configBuffer  string
	configFetcher *config.Fetcher
	vpnController *vpn.Controller
	configWatcher *config.Watcher
	trayMenu      *fyne.Menu
	trayStartItem *fyne.MenuItem
	trayStopItem  *fyne.MenuItem
	// hidden is true while the window is closed to the tray.
	hidden bool
	// closing tells the background goroutines that the window is going away.
	closing  atomic.Bool
	quitOnce sync.Once
	shutOnce sync.Once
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

// Run shows the window and returns when go-sing is quit; every value on calls
// brings the window back, as a second start of go-sing asks for.
func (a *App) Run(calls <-chan struct{}, letNextStart func()) {
	a.letNextStart = letNextStart
	a.setupUI()
	go a.vpnController.KeepSingBoxInstalled()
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

func (a *App) setupUI() {
	a.fyneApp = app.New()
	a.fyneApp.SetIcon(a.icon)
	a.fyneApp.Lifecycle().SetOnStopped(func() { a.closing.Store(true) })

	a.window = a.fyneApp.NewWindow("Go Sing VPN Client (v1.1)")
	a.window.Resize(fyne.NewSize(800, 600))

	a.createComponents()
	layout := a.createLayout()
	a.window.SetContent(layout)
	a.setupSystemTray()

	a.window.SetCloseIntercept(func() {
		a.hidden = true
		a.window.Hide()
	})

	a.vpnController.OnChange(func() { a.onUI(a.updateButtonStates) })
	a.vpnController.OnDeliveryConfig(a.adoptDefaultSubscription)
	a.configWatcher = config.NewConfigWatcher(a.configFetcher, a, func() { a.configSaved(true) })
	a.configWatcher.Start()

	a.window.Show()

	a.loadAppConfig()
	a.showSingBoxConfig()

	a.startAutomation()
}

func (a *App) createComponents() {
	a.urlEntry = widget.NewEntry()
	a.urlEntry.SetPlaceHolder("Enter subscription URL...")

	a.startBtn = widget.NewButton("Start", a.handleStartVPN)
	a.stopBtn = widget.NewButton("Stop", a.handleStopVPN)
	a.stopBtn.Disable()

	a.configText = widget.NewRichText()
	a.configText.Resize(fyne.NewSize(380, 300))
	a.configText.Wrapping = fyne.TextWrapWord

	a.logsText = widget.NewRichText()
	a.logsText.Resize(fyne.NewSize(380, 300))
	a.logsText.Wrapping = fyne.TextWrapWord
	a.Log("Application started")
}

func (a *App) createLayout() *container.Split {
	urlContainer := container.NewBorder(nil, nil, nil, widget.NewButton("Update Config", a.handleUpdateConfig), a.urlEntry)
	quitBtn := widget.NewButton("Quit", a.handleQuit)
	buttonContainer := container.NewHBox(a.startBtn, a.stopBtn)
	configScroll := container.NewScroll(a.configText)
	configScroll.SetMinSize(fyne.NewSize(380, 300))

	configHeader := container.NewBorder(nil, nil, widget.NewLabel("Configuration:"), widget.NewButton("Copy Config", a.handleCopyConfig), nil)

	topSection := container.NewVBox(
		widget.NewLabel("Subscription URL:"),
		urlContainer,
		quitBtn,
		widget.NewSeparator(),
		buttonContainer,
		widget.NewSeparator(),
		configHeader,
	)

	leftSide := container.NewBorder(topSection, nil, nil, nil, configScroll)

	a.logsScroll = container.NewScroll(a.logsText)
	a.logsScroll.SetMinSize(fyne.NewSize(380, 300))

	logsHeader := container.NewBorder(nil, nil, widget.NewLabel("Logs:"), widget.NewButton("Copy Logs", a.handleCopyLogs), nil)
	rightSide := container.NewBorder(logsHeader, nil, nil, nil, a.logsScroll)

	split := container.NewHSplit(leftSide, rightSide)
	split.Offset = 0.5
	return split
}

func (a *App) setupSystemTray() {
	desk, ok := a.fyneApp.(desktop.App)
	if !ok {
		return
	}
	a.trayStartItem = fyne.NewMenuItem("Start VPN", a.handleStartVPN)
	a.trayStopItem = fyne.NewMenuItem("Stop VPN", a.handleStopVPN)
	a.trayStopItem.Disabled = true
	quitItem := fyne.NewMenuItem("Quit", a.handleQuit)
	// Where Windows is not set to English the toolkit would add a quit item of its own, which skips handleQuit.
	quitItem.IsQuit = true

	a.trayMenu = fyne.NewMenu("Sing-Box VPN",
		fyne.NewMenuItem("Show", a.showWindow),
		a.trayStartItem,
		a.trayStopItem,
		fyne.NewMenuItemSeparator(),
		quitItem,
	)
	desk.SetSystemTrayMenu(a.trayMenu)

	// The toolkit ends the app when its hidden window is asked to close, as "taskkill" without /F does.
	for _, window := range a.fyneApp.Driver().AllWindows() {
		if window.Title() == "SystrayMonitor" {
			window.SetCloseIntercept(a.handleQuit)
		}
	}
}

func (a *App) showWindow() {
	if a.hidden {
		a.hidden = false
		a.drawLogs()
	}
	a.window.Show()
	restoreIfMinimised(a.window)
	a.window.RequestFocus()
}

func (a *App) handleUpdateConfig() {
	url := strings.TrimSpace(a.urlEntry.Text)
	if url == "" {
		a.Log("Error: Please enter a subscription URL")
		return
	}

	a.Log("Fetching configuration from: " + url)

	go func() {
		changed, err := a.configFetcher.FetchConfig(url)
		if err != nil {
			a.Log("Error fetching config: " + err.Error())
			return
		}

		err = a.configFetcher.SetSubscriptionURL(url)
		if err != nil {
			a.Log("Warning: Could not save subscription URL: " + err.Error())
		}

		a.configWatcher.UpdateURL(url)

		a.Log("Configuration updated successfully")
		a.configSaved(changed)
	}()
}

// configSaved shows the config, and says so when a running sing-box still has the one before: it reads its config only once.
func (a *App) configSaved(changed bool) {
	if changed && a.vpnController.Status().State != vpn.Stopped {
		a.Log("The VPN keeps running with the previous config; the new one takes effect at the next start")
	}
	a.onUI(a.showSingBoxConfig)
}

func (a *App) loadAppConfig() {
	appConfig, err := a.configFetcher.LoadAppConfig()
	if err != nil {
		a.Log("Warning: Could not read the saved settings: " + err.Error())
		return
	}
	if appConfig.SubscriptionURL != "" {
		a.urlEntry.SetText(appConfig.SubscriptionURL)
		a.followSubscription(appConfig.SubscriptionURL)
	}
}

func (a *App) followSubscription(url string) {
	a.configWatcher.UpdateURL(url)
	go func() {
		changed, err := a.configFetcher.FetchConfig(url)
		if err != nil {
			a.Log("Error auto-fetching sing-box config: " + err.Error())
			return
		}
		a.configSaved(changed)
	}()
}

func (a *App) adoptDefaultSubscription(delivery *config.DeliveryConfig) {
	url := delivery.DefaultSubscriptionURL
	adopted, err := a.configFetcher.AdoptDefaultSubscriptionURL(url)
	if err != nil {
		a.Log("Warning: Could not save subscription URL: " + err.Error())
		return
	}
	if !adopted {
		return
	}
	a.onUI(func() {
		// A URL that the user is typing just now stays.
		if strings.TrimSpace(a.urlEntry.Text) == "" {
			a.urlEntry.SetText(url)
		}
	})
	a.followSubscription(url)
}

// showSingBoxConfig brings the config view and the buttons in line with config.json.
func (a *App) showSingBoxConfig() {
	defer a.updateButtonStates()

	configPath, err := a.configFetcher.GetConfigPath()
	if err != nil {
		return
	}
	configData, err := os.ReadFile(configPath)
	if err != nil || string(configData) == a.configBuffer {
		return
	}
	a.configBuffer = string(configData)

	shown := a.configBuffer
	var formatted interface{}
	if err := json.Unmarshal(configData, &formatted); err == nil {
		prettyJSON, _ := json.MarshalIndent(formatted, "", "  ")
		shown = string(prettyJSON)
	}
	setLines(a.configText, strings.Split(shown, "\n"))
}

// lineStyle is the code block's style made inline, so that every line can be a segment of its own.
var lineStyle = widget.RichTextStyle{
	ColorName: widget.RichTextStyleCodeBlock.ColorName,
	Inline:    true,
	SizeName:  widget.RichTextStyleCodeBlock.SizeName,
	TextStyle: widget.RichTextStyleCodeBlock.TextStyle,
}

// setLines shows lines the way one code block would: with all of them in one
// block, the toolkit's work grows with the square of their number.
func setLines(view *widget.RichText, lines []string) {
	segments := make([]widget.RichTextSegment, len(lines))
	for i, line := range lines {
		if i < len(lines)-1 {
			line += "\n"
		}
		segments[i] = &widget.TextSegment{Style: lineStyle, Text: line}
	}
	view.Segments = segments
	view.Refresh()
}

// watchConfigFile notices a config.json that something other than go-sing has
// put in place, changed or removed.
func (a *App) watchConfigFile() {
	configPath, err := a.configFetcher.GetConfigPath()
	if err != nil {
		return
	}
	var size int64 = -1
	var modified time.Time
	for !a.closing.Load() {
		var nowSize int64 = -1
		var nowModified time.Time
		if info, err := os.Stat(configPath); err == nil {
			nowSize, nowModified = info.Size(), info.ModTime()
		}
		if nowSize != size || !nowModified.Equal(modified) {
			size, modified = nowSize, nowModified
			a.onUI(a.showSingBoxConfig)
		}
		time.Sleep(2 * time.Second)
	}
}

func (a *App) handleStartVPN() {
	if err := a.vpnController.StartVPN(); err != nil {
		a.Log("Error starting VPN: " + err.Error())
	}
}

func (a *App) handleStopVPN() {
	a.vpnController.StopVPN()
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

func (a *App) updateButtonStates() {
	status := a.vpnController.Status()
	label := a.startLabel(status)
	if a.startBtn.Text != label {
		a.startBtn.SetText(label)
	}

	startEnabled := label == "Start" && status.State == vpn.Stopped
	stopEnabled := status.State == vpn.Starting || status.State == vpn.Running
	setEnabled(a.startBtn, startEnabled)
	setEnabled(a.stopBtn, stopEnabled)
	a.updateTrayItems(label, startEnabled, stopEnabled)
}

// startLabel is what the Start button reads; the button doubles as the status display.
func (a *App) startLabel(status vpn.Status) string {
	switch {
	case status.State == vpn.Starting:
		return "Starting..."
	case status.State == vpn.Stopping:
		return "Stopping..."
	case status.State == vpn.Running:
		return "Start"
	case status.SingBox == vpn.Checking:
		return "Initializing..."
	case status.SingBox == vpn.Missing:
		return "Downloading..."
	case !a.configExists():
		return "No Config"
	}
	return "Start"
}

func setEnabled(button *widget.Button, enabled bool) {
	if enabled == button.Disabled() {
		if enabled {
			button.Enable()
		} else {
			button.Disable()
		}
	}
}

func (a *App) updateTrayItems(startLabel string, startEnabled, stopEnabled bool) {
	if a.trayMenu == nil {
		return
	}

	label := "Start VPN"
	if startLabel != "Start" {
		label = "Start VPN (" + startLabel + ")"
	}
	if a.trayStartItem.Label == label && a.trayStartItem.Disabled == !startEnabled && a.trayStopItem.Disabled == !stopEnabled {
		return
	}
	a.trayStartItem.Label = label
	a.trayStartItem.Disabled = !startEnabled
	a.trayStopItem.Disabled = !stopEnabled
	a.trayMenu.Refresh()
}

func (a *App) configExists() bool {
	configPath, err := a.configFetcher.GetConfigPath()
	if err != nil {
		return false
	}

	_, err = os.Stat(configPath)
	return err == nil
}

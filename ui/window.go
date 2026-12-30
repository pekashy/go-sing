package ui

import (
	"go-sing/config"
	"go-sing/internal/appversion"
	"go-sing/vpn"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

func (a *App) setupUI() {
	a.fyneApp = app.New()
	a.fyneApp.SetIcon(a.icon)
	a.fyneApp.Lifecycle().SetOnStopped(func() { a.closing.Store(true) })

	a.window = a.fyneApp.NewWindow("Go Sing VPN Client (v" + appversion.Number + ")")
	a.window.Resize(fyne.NewSize(800, 600))

	a.logs.note = leftOutNoteFor(a.vpnController.SingBoxLogName())
	a.createComponents()
	layout := a.createLayout()
	a.window.SetContent(layout)
	a.setupSystemTray()

	a.window.SetCloseIntercept(func() {
		a.hidden = true
		a.window.Hide()
	})

	a.vpnController.OnChange(func() { a.onUI(a.updateButtonStates) })
	// Traffic goes past the VPN from now on, which a user whose window is closed would not see.
	a.vpnController.OnLost(func() { a.onUI(a.showWindow) })
	a.vpnController.OnDeliveryConfig(a.adoptDefaultSubscription)
	a.configWatcher = config.NewWatcher(a.configFetcher, a, func() { a.configSaved(true) })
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

	a.configText = newLineView()
	a.logsText = newLineView()
	a.Log("Application started")
}

func (a *App) createLayout() *container.Split {
	urlContainer := container.NewBorder(nil, nil, nil, widget.NewButton("Update Config", a.handleUpdateConfig), a.urlEntry)
	quitBtn := widget.NewButton("Quit", a.handleQuit)
	buttonContainer := container.NewHBox(a.startBtn, a.stopBtn)
	configScroll := a.configText.scroll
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

	a.logsScroll = a.logsText.scroll
	a.logsScroll.SetMinSize(fyne.NewSize(380, 300))

	logsHeader := container.NewBorder(nil, nil, widget.NewLabel("Logs:"), widget.NewButton("Copy Logs", a.handleCopyLogs), nil)
	rightSide := container.NewBorder(logsHeader, nil, nil, nil, a.logsScroll)

	split := container.NewHSplit(leftSide, rightSide)
	split.Offset = 0.5
	return split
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

func (a *App) handleStartVPN() {
	if err := a.vpnController.StartVPN(); err != nil {
		a.Log("Error starting VPN: " + err.Error())
	}
}

func (a *App) handleStopVPN() {
	a.vpnController.StopVPN()
}

func (a *App) updateButtonStates() {
	status := a.vpnController.Status()
	label, startEnabled := startButton(status, a.configExists)
	if a.startBtn.Text != label {
		a.startBtn.SetText(label)
	}

	stopEnabled := status.State == vpn.Starting || status.State == vpn.Running
	setEnabled(a.startBtn, startEnabled)
	setEnabled(a.stopBtn, stopEnabled)
	a.updateTrayItems(label, startEnabled, stopEnabled, status.State)
}

// The Start button doubles as the status display.
func startButton(status vpn.Status, haveConfig func() bool) (label string, enabled bool) {
	switch {
	case status.State == vpn.Starting:
		return "Starting...", false
	case status.State == vpn.Stopping:
		return "Stopping...", false
	case status.State == vpn.Running:
		return "Connected", false
	case status.SingBox == vpn.Checking:
		return "Initializing...", false
	case status.SingBox == vpn.NoDataFolder:
		// The log says why, and what to do.
		return "No Data Folder", false
	case status.SingBox == vpn.Missing:
		return "Downloading...", false
	case status.SingBox == vpn.Damaged:
		// The log says what is wrong, and that go-sing's installer puts it right.
		return "Reinstall go-sing", false
	case !haveConfig():
		return "No Config", false
	}
	return "Start", true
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

package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
)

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

	// The toolkit's own answer to a close request for its hidden window does not get as far as ending go-sing, and the VPN stays up.
	for _, window := range a.fyneApp.Driver().AllWindows() {
		if window.Title() == "SystrayMonitor" {
			window.SetCloseIntercept(a.handleQuit)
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

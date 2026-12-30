package ui

import (
	"go-sing/vpn"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/systray"
)

func (a *App) setupSystemTray() {
	desk, ok := a.fyneApp.(desktop.App)
	if !ok {
		return
	}
	a.desk = desk
	a.trayIconOn, a.trayIconOff = a.icon, greyed(a.icon)
	// Once the notification area is ready the toolkit puts in it the icon that it was given last, so the icon of a VPN
	// that is not connected must come before the menu.
	desk.SetSystemTrayIcon(a.trayIconOff)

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
	_, a.trayTooltip = trayStatus(vpn.Stopped)
	systray.SetTooltip(a.trayTooltip)

	// The toolkit's own answer to a close request for its hidden window does not get as far as ending go-sing, and the VPN stays up.
	for _, window := range a.fyneApp.Driver().AllWindows() {
		if window.Title() == "SystrayMonitor" {
			window.SetCloseIntercept(a.handleQuit)
		}
	}
}

func (a *App) updateTrayItems(startLabel string, startEnabled, stopEnabled bool, state vpn.State) {
	if a.trayMenu == nil {
		return
	}
	a.updateTrayStatus(state)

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

// updateTrayStatus shows in the notification area whether the VPN is connected: go-sing has no kill switch, so
// traffic goes past the VPN whenever it is not.
func (a *App) updateTrayStatus(state vpn.State) {
	connected, tooltip := trayStatus(state)
	if connected != a.trayConnected {
		a.trayConnected = connected
		icon := a.trayIconOff
		if connected {
			icon = a.trayIconOn
		}
		a.desk.SetSystemTrayIcon(icon)
	}
	if tooltip != a.trayTooltip {
		a.trayTooltip = tooltip
		systray.SetTooltip(tooltip)
	}
}

// trayStatus is what the notification area shows of the VPN: the icon in its colours only while the VPN is
// connected, and a tooltip that says how things stand.
func trayStatus(state vpn.State) (connected bool, tooltip string) {
	switch state {
	case vpn.Running:
		return true, "Go Sing VPN: connected"
	case vpn.Starting:
		return false, "Go Sing VPN: connecting..."
	case vpn.Stopping:
		return false, "Go Sing VPN: disconnecting..."
	}
	return false, "Go Sing VPN: not connected"
}

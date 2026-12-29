package ui

import (
	"go-sing/config"
	"go-sing/vpn"
	"strings"
)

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

// configSaved shows the config, and says so when a running sing-box still has the one before: it reads its config only once.
func (a *App) configSaved(changed bool) {
	if changed && a.vpnController.Status().State != vpn.Stopped {
		a.Log("The VPN keeps running with the previous config; the new one takes effect at the next start")
	}
	a.onUI(a.showSingBoxConfig)
}

package ui

import (
	"errors"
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
		changed, err := a.configFetcher.ChangeSubscription(url)
		var notSaved *config.NotSavedError
		switch {
		case errors.Is(err, config.ErrSuperseded):
			a.Log("The configuration from " + url + " came after you had asked for another one, so it was not used")
			return
		case errors.As(err, &notSaved):
			a.Log("Warning: " + err.Error())
		case err != nil:
			a.Log("Error fetching config: " + err.Error())
			return
		}

		a.configWatcher.UpdateURL(url)

		a.Log("Configuration updated successfully")
		a.configSaved(changed)
	}()
}

func (a *App) loadAppConfig() {
	// What go-sing finds wrong with its settings file, now or later, goes to the log.
	a.configFetcher.OnSettingsDamage(func(damage string) { a.Log("Warning: " + damage) })
	// An installed go-sing begins with the subscription of the go-sing that its installer stopped.
	for _, line := range a.configFetcher.TakeOverOlder() {
		a.Log(line)
	}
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
		if errors.Is(err, config.ErrSuperseded) {
			return
		}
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
	if errors.Is(err, config.ErrSettingsLost) {
		a.refusedDefault.Do(func() { a.Log("The default subscription was not set up: " + err.Error()) })
		return
	}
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

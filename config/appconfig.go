package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type AppConfig struct {
	SubscriptionURL       string `json:"subscription_url"`
	CurrentSingBoxVersion string `json:"current_sing_box_version"`
}

func (f *Fetcher) LoadAppConfig() (*AppConfig, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.loadAppConfig()
}

func (f *Fetcher) loadAppConfig() (*AppConfig, error) {
	dir, err := f.DataDir()
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(filepath.Join(dir, appConfigFile))
	if err != nil {
		if os.IsNotExist(err) {
			return &AppConfig{}, nil
		}
		return nil, fmt.Errorf("failed to read app config: %w", err)
	}

	var appConfig AppConfig
	// A file that a crash left empty or cut off counts as no settings; the next save repairs it.
	if json.Unmarshal(data, &appConfig) != nil {
		return &AppConfig{}, nil
	}
	return &appConfig, nil
}

// changeAppConfig applies a change to the saved settings; change reports
// whether it altered anything.
func (f *Fetcher) changeAppConfig(change func(*AppConfig) bool) (bool, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	appConfig, err := f.loadAppConfig()
	if err != nil {
		return false, err
	}
	if !change(appConfig) {
		return false, nil
	}

	dir, err := f.DataDir()
	if err != nil {
		return false, err
	}
	data, err := json.MarshalIndent(appConfig, "", "  ")
	if err != nil {
		return false, fmt.Errorf("failed to marshal app config: %w", err)
	}
	if err := writeFileAtomically(filepath.Join(dir, appConfigFile), data); err != nil {
		return false, fmt.Errorf("failed to save app config: %w", err)
	}
	return true, nil
}

func (f *Fetcher) SetSubscriptionURL(url string) error {
	_, err := f.changeAppConfig(func(appConfig *AppConfig) bool {
		changed := appConfig.SubscriptionURL != url
		appConfig.SubscriptionURL = url
		return changed
	})
	return err
}

func (f *Fetcher) AdoptDefaultSubscriptionURL(url string) (bool, error) {
	if url == "" {
		return false, nil
	}
	return f.changeAppConfig(func(appConfig *AppConfig) bool {
		if appConfig.SubscriptionURL != "" {
			return false
		}
		appConfig.SubscriptionURL = url
		return true
	})
}

func (f *Fetcher) UpdateSingBoxVersion(version string) error {
	_, err := f.changeAppConfig(func(appConfig *AppConfig) bool {
		changed := appConfig.CurrentSingBoxVersion != version
		appConfig.CurrentSingBoxVersion = version
		return changed
	})
	return err
}

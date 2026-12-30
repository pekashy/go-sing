package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type AppConfig struct {
	SubscriptionURL       string `json:"subscription_url"`
	CurrentSingBoxVersion string `json:"current_sing_box_version"`
	// OlderSeen is the number of the last go-sing that go-sing's installer stopped and this one has dealt with.
	OlderSeen int64 `json:"older_seen,omitempty"`
}

// damagedSuffix names the copy of a settings file that go-sing could not read, which it keeps for the user. Later
// copies get a number after it.
const damagedSuffix = ".damaged"

// renameFile moves a damaged settings file aside; a test makes it fail.
var renameFile = os.Rename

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

	path := filepath.Join(dir, appConfigFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			f.known = &AppConfig{}
			return &AppConfig{}, nil
		}
		return nil, fmt.Errorf("failed to read app config: %w", err)
	}

	var appConfig AppConfig
	// A file that was edited by hand may have what go-sing's reading of a sing-box config forgives: a byte order
	// mark, comments, a trailing comma.
	if len(bytes.TrimSpace(data)) == 0 || json.Unmarshal(asStrictJSON(data), &appConfig) == nil {
		known := appConfig
		f.known = &known
		return &appConfig, nil
	}
	return f.keepDamagedSettings(path)
}

// keepDamagedSettings moves a settings file that go-sing could not read aside, since the next save would replace it,
// and it may name the user's subscription. A file that goes bad while go-sing runs is replaced by the settings that
// go-sing read or saved last; when go-sing starts it knows none, and it starts without settings.
func (f *Fetcher) keepDamagedSettings(path string) (*AppConfig, error) {
	kept, err := keepAside(path)
	if err != nil {
		// Then every save fails, as it would replace the file.
		return nil, fmt.Errorf("the settings file %s could not be read, nor be kept aside: %w", path, err)
	}
	f.lost = true
	if f.known == nil {
		f.tellDamage(fmt.Sprintf("the settings file %s could not be read, so go-sing starts without its settings; "+
			"it is kept as %s", path, filepath.Base(kept)))
		return &AppConfig{}, nil
	}
	restored := *f.known
	if err := saveSettings(path, &restored); err != nil {
		// Back in its place, the file is looked at again next time.
		os.Rename(kept, path)
		return nil, fmt.Errorf("the settings file %s could not be read, nor be written anew: %w", path, err)
	}
	f.tellDamage(fmt.Sprintf("the settings file %s could not be read, so go-sing saved the settings that it had read "+
		"before in its place; the file is kept as %s", path, filepath.Base(kept)))
	return &restored, nil
}

// keepAside renames a file to a name that no earlier copy has, and returns that name.
func keepAside(path string) (string, error) {
	kept := path + damagedSuffix
	for n := 2; ; n++ {
		if _, err := os.Lstat(kept); os.IsNotExist(err) {
			break
		}
		if n > 99 {
			return "", fmt.Errorf("%s and 98 more copies are there already", filepath.Base(path+damagedSuffix))
		}
		kept = fmt.Sprintf("%s%s.%d", path, damagedSuffix, n)
	}
	return kept, renameFile(path, kept)
}

// OnSettingsDamage has report called, on a goroutine of its own, whenever go-sing finds that it cannot read its
// settings file; what it found before is reported at once.
func (f *Fetcher) OnSettingsDamage(report func(string)) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.reportDamage = report
	if found := f.damage; len(found) > 0 {
		go func() {
			for _, damage := range found {
				report(damage)
			}
		}()
	}
	f.damage = nil
}

// tellDamage is for a caller that holds the mutex.
func (f *Fetcher) tellDamage(damage string) {
	if f.reportDamage == nil {
		f.damage = append(f.damage, damage)
		return
	}
	go f.reportDamage(damage)
}

func saveSettings(path string, settings *AppConfig) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal app config: %w", err)
	}
	if err := writeFileAtomically(path, data); err != nil {
		return fmt.Errorf("failed to save app config: %w", err)
	}
	return nil
}

// changeAppConfig applies a change to the saved settings; change reports
// whether it altered anything.
func (f *Fetcher) changeAppConfig(change func(*AppConfig) bool) (bool, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.changeAppConfigLocked(change)
}

func (f *Fetcher) changeAppConfigLocked(change func(*AppConfig) bool) (bool, error) {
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
	if err := saveSettings(filepath.Join(dir, appConfigFile), appConfig); err != nil {
		return false, err
	}
	saved := *appConfig
	f.known = &saved
	return true, nil
}

// SetSubscriptionURL saves the address of a subscription without fetching it; a choice of the user's goes through
// ChangeSubscription.
func (f *Fetcher) SetSubscriptionURL(url string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	_, err := f.changeAppConfigLocked(func(appConfig *AppConfig) bool {
		changed := appConfig.SubscriptionURL != url
		appConfig.SubscriptionURL = url
		return changed
	})
	if err == nil {
		f.followed, f.followedKnown = url, true
	}
	return err
}

// ErrSettingsLost is why go-sing does not take the delivery config's subscription for a user whose settings it
// could not read: their own subscription may be in the file that it kept aside.
var ErrSettingsLost = errors.New("go-sing keeps the default subscription out while the settings file that it could not " +
	"read is there (" + appConfigFile + damagedSuffix + "), as that file may name the subscription that you had")

// AdoptDefaultSubscriptionURL makes the delivery config's subscription the user's, unless the user has one or has
// asked for one. It returns ErrSettingsLost if the user had settings that go-sing could not read.
func (f *Fetcher) AdoptDefaultSubscriptionURL(url string) (bool, error) {
	if url == "" {
		return false, nil
	}
	f.mutex.Lock()
	defer f.mutex.Unlock()
	lost := false
	adopted, err := f.changeAppConfigLocked(func(appConfig *AppConfig) bool {
		if appConfig.SubscriptionURL != "" || f.asked > 0 {
			return false
		}
		lost = f.lostSettings()
		if lost {
			return false
		}
		appConfig.SubscriptionURL = url
		return true
	})
	if lost {
		return false, ErrSettingsLost
	}
	if adopted {
		f.followed, f.followedKnown = url, true
	}
	return adopted, err
}

// lostSettings is for a caller that holds the mutex.
func (f *Fetcher) lostSettings() bool {
	if f.lost {
		return true
	}
	dir, err := f.DataDir()
	if err != nil {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), appConfigFile+damagedSuffix) {
			return true
		}
	}
	return false
}

func (f *Fetcher) UpdateSingBoxVersion(version string) error {
	_, err := f.changeAppConfig(func(appConfig *AppConfig) bool {
		changed := appConfig.CurrentSingBoxVersion != version
		appConfig.CurrentSingBoxVersion = version
		return changed
	})
	return err
}

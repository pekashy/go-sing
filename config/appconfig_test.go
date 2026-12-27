package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsKeepWhatIsNotBeingChanged(t *testing.T) {
	fetcher, dir := newFetcher(t)

	if err := fetcher.UpdateSingBoxVersion("1.2.3"); err != nil {
		t.Fatal(err)
	}
	if err := fetcher.SetSubscriptionURL("https://example.com/sub"); err != nil {
		t.Fatal(err)
	}
	settings, err := fetcher.LoadAppConfig()
	if err != nil {
		t.Fatal(err)
	}
	if settings.SubscriptionURL != "https://example.com/sub" || settings.CurrentSingBoxVersion != "1.2.3" {
		t.Errorf("after setting the version and then the URL the settings are %+v", *settings)
	}

	if adopted, err := fetcher.AdoptDefaultSubscriptionURL("https://example.com/default"); err != nil || adopted {
		t.Errorf("the default subscription replaced a saved one: adopted=%v, err=%v", adopted, err)
	}

	// A file that is rewritten with the same bytes is still another file.
	before := identityOf(t, filepath.Join(dir, appConfigFile))
	if err := fetcher.SetSubscriptionURL("https://example.com/sub"); err != nil {
		t.Fatal(err)
	}
	if err := fetcher.UpdateSingBoxVersion("1.2.3"); err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, identityOf(t, filepath.Join(dir, appConfigFile))) {
		t.Errorf("saving the same URL and the same version rewrote the settings file")
	}
}

func TestDamagedSettingsCountAsNone(t *testing.T) {
	fetcher, dir := newFetcher(t)
	for name, content := range map[string]string{"empty": "", "cut off": `{"subscription_url": "https://exa`} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, appConfigFile), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		settings, err := fetcher.LoadAppConfig()
		if err != nil || *settings != (AppConfig{}) {
			t.Errorf("%s settings file: got %+v, %v; want empty settings and no error", name, settings, err)
		}
		if adopted, err := fetcher.AdoptDefaultSubscriptionURL("https://example.com/default"); err != nil || !adopted {
			t.Errorf("%s settings file: the default subscription was not adopted: %v, %v", name, adopted, err)
		}
		repaired, _ := os.ReadFile(filepath.Join(dir, appConfigFile))
		if !strings.Contains(string(repaired), `"subscription_url": "https://example.com/default"`) {
			t.Errorf("%s settings file: after a save it holds %q", name, repaired)
		}
	}
}

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestEmptySettingsCountAsNone(t *testing.T) {
	fetcher, dir := newFetcher(t)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, appConfigFile), nil, 0644); err != nil {
		t.Fatal(err)
	}
	settings, err := fetcher.LoadAppConfig()
	if err != nil || *settings != (AppConfig{}) || fetcher.lost || len(fetcher.damage) != 0 {
		t.Errorf("an empty settings file: got %+v, %v, damage %q; want empty settings and no complaint", settings, err, fetcher.damage)
	}
	if adopted, err := fetcher.AdoptDefaultSubscriptionURL("https://example.com/default"); err != nil || !adopted {
		t.Errorf("the default subscription was not adopted: %v, %v", adopted, err)
	}
	saved, _ := os.ReadFile(filepath.Join(dir, appConfigFile))
	if !strings.Contains(string(saved), `"subscription_url": "https://example.com/default"`) {
		t.Errorf("after a save the settings file holds %q", saved)
	}
}

// damageReports collects what the fetcher reports about settings files that it could not read.
func damageReports(fetcher *Fetcher) <-chan string {
	reports := make(chan string, 10)
	fetcher.OnSettingsDamage(func(damage string) { reports <- damage })
	return reports
}

func nextReport(t *testing.T, reports <-chan string) string {
	t.Helper()
	select {
	case damage := <-reports:
		return damage
	case <-time.After(5 * time.Second):
		t.Fatal("no damage was reported")
		return ""
	}
}

func noMoreReports(t *testing.T, reports <-chan string) {
	t.Helper()
	select {
	case damage := <-reports:
		t.Errorf("a damage was reported again: %q", damage)
	case <-time.After(100 * time.Millisecond):
	}
}

func writeSettings(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, appConfigFile), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func readFile(dir, name string) string {
	content, _ := os.ReadFile(filepath.Join(dir, name))
	return string(content)
}

// A settings file that cannot be read may hold the user's own subscription: it is kept, the user is told, and the
// default subscription does not take its place.
func TestDamagedSettingsAreKeptAside(t *testing.T) {
	fetcher, dir := newFetcher(t)
	damaged := `{"subscription_url": "https://exa`
	writeSettings(t, dir, damaged)

	settings, err := fetcher.LoadAppConfig()
	if err != nil || *settings != (AppConfig{}) {
		t.Fatalf("got %+v, %v; want empty settings and no error", settings, err)
	}
	if kept := readFile(dir, appConfigFile+damagedSuffix); kept != damaged {
		t.Errorf("the damaged file was not kept: %s%s holds %q", appConfigFile, damagedSuffix, kept)
	}
	// What was found before the window was there is told once it is.
	reports := damageReports(fetcher)
	if damage := nextReport(t, reports); !strings.Contains(damage, "starts without its settings") || !strings.Contains(damage, appConfigFile+damagedSuffix) {
		t.Errorf("the window is told %q", damage)
	}
	noMoreReports(t, reports)
	if adopted, err := fetcher.AdoptDefaultSubscriptionURL("https://example.com/default"); adopted || !errors.Is(err, ErrSettingsLost) {
		t.Errorf("the default subscription replaced settings that could not be read: adopted=%v, err=%v", adopted, err)
	}

	// While the damaged file is there, a later run does not adopt the default either; once the user has dealt with it,
	// it does.
	later := NewFetcherIn(dir)
	if adopted, err := later.AdoptDefaultSubscriptionURL("https://example.com/default"); adopted || !errors.Is(err, ErrSettingsLost) {
		t.Errorf("a later run adopted the default subscription beside the damaged file: adopted=%v, err=%v", adopted, err)
	}
	if err := os.Remove(filepath.Join(dir, appConfigFile+damagedSuffix)); err != nil {
		t.Fatal(err)
	}
	if adopted, err := NewFetcherIn(dir).AdoptDefaultSubscriptionURL("https://example.com/default"); !adopted || err != nil {
		t.Errorf("without the damaged file the default subscription was not adopted: adopted=%v, err=%v", adopted, err)
	}
}

// A settings file that goes bad while go-sing runs, as when it is edited by hand, must not cost the user the
// subscription: go-sing saves what it knows in its place, and says so at once.
func TestSettingsThatGoBadWhileGoSingRunsAreSavedAgain(t *testing.T) {
	fetcher, dir := newFetcher(t)
	reports := damageReports(fetcher)
	if err := fetcher.SetSubscriptionURL("https://example.com/sub"); err != nil {
		t.Fatal(err)
	}
	if err := fetcher.UpdateSingBoxVersion("1.2.3"); err != nil {
		t.Fatal(err)
	}

	first := `{"subscription_url": "https://example.com/other",`
	writeSettings(t, dir, first)
	// The installer records a new version.
	if err := fetcher.UpdateSingBoxVersion("1.2.4"); err != nil {
		t.Fatal(err)
	}
	if damage := nextReport(t, reports); !strings.Contains(damage, "saved the settings that it had read before") || !strings.Contains(damage, appConfigFile+damagedSuffix) {
		t.Errorf("the window is told %q", damage)
	}
	if settings, err := NewFetcherIn(dir).LoadAppConfig(); err != nil || *settings != (AppConfig{SubscriptionURL: "https://example.com/sub", CurrentSingBoxVersion: "1.2.4"}) {
		t.Errorf("a later run reads %+v, %v; want the subscription and the new version", settings, err)
	}

	// A copy from before is not replaced by a later one.
	second := `{"subscription_url": "https://example.com/third"}}`
	writeSettings(t, dir, second)
	if settings, err := fetcher.LoadAppConfig(); err != nil || settings.SubscriptionURL != "https://example.com/sub" {
		t.Errorf("got %+v, %v; want the settings from before", settings, err)
	}
	if damage := nextReport(t, reports); !strings.Contains(damage, appConfigFile+damagedSuffix+".2") {
		t.Errorf("the window is told %q", damage)
	}
	if kept := readFile(dir, appConfigFile+damagedSuffix); kept != first {
		t.Errorf("the first damaged file holds %q, want %q", kept, first)
	}
	if kept := readFile(dir, appConfigFile+damagedSuffix+".2"); kept != second {
		t.Errorf("the second damaged file holds %q, want %q", kept, second)
	}
	noMoreReports(t, reports)
	if err := os.Remove(filepath.Join(dir, appConfigFile+damagedSuffix)); err != nil {
		t.Fatal(err)
	}
	if !NewFetcherIn(dir).lostSettings() {
		t.Errorf("a numbered copy of a damaged file does not keep the default subscription out")
	}
}

func TestDamagedSettingsThatCannotBeKeptAsideAreNotSavedOver(t *testing.T) {
	fetcher, dir := newFetcher(t)
	damaged := `{"subscription_url": "https://exa`
	writeSettings(t, dir, damaged)
	defer func(rename func(string, string) error) { renameFile = rename }(renameFile)
	renameFile = func(string, string) error { return errors.New("refused by the test") }

	if settings, err := fetcher.LoadAppConfig(); err == nil {
		t.Errorf("got %+v and no error from settings that could not be read nor kept aside", settings)
	}
	if err := fetcher.UpdateSingBoxVersion("1.2.3"); err == nil {
		t.Errorf("a version was saved over settings that could not be read")
	}
	if content := readFile(dir, appConfigFile); content != damaged {
		t.Errorf("the settings file holds %q, want the damaged file as it was", content)
	}
}

func TestChoiceOfTheUserComesBeforeTheDefault(t *testing.T) {
	fetcher, _ := newFetcher(t)
	chosen := newHeldServer(t, `{"log": {}}`)
	result := make(chan error, 1)
	go func() {
		_, err := fetcher.ChangeSubscription(chosen.URL)
		result <- err
	}()
	chosen.waitAsked(t)
	if adopted, err := fetcher.AdoptDefaultSubscriptionURL("https://example.com/default"); adopted || err != nil {
		t.Errorf("the default subscription was adopted while the user's choice was on its way: adopted=%v, err=%v", adopted, err)
	}
	chosen.release()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if settings, _ := fetcher.LoadAppConfig(); settings.SubscriptionURL != chosen.URL {
		t.Errorf("the saved subscription is %q, want the user's %q", settings.SubscriptionURL, chosen.URL)
	}
}

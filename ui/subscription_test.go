package ui

import (
	"go-sing/config"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"
)

func TestDefaultSubscriptionThatWaitsIsLoggedOnce(t *testing.T) {
	test.NewApp()
	dir := t.TempDir()
	// A settings file that go-sing could not read keeps the default subscription out.
	if err := os.WriteFile(filepath.Join(dir, "app_config.json.damaged"), []byte(`{"subscription_url": "https://exa`), 0644); err != nil {
		t.Fatal(err)
	}
	a := &App{configFetcher: config.NewFetcherIn(dir), hidden: true}
	delivery := &config.DeliveryConfig{DefaultSubscriptionURL: "https://example.com/default"}
	// The installer looks at the delivery config every hour.
	for i := 0; i < 3; i++ {
		a.adoptDefaultSubscription(delivery)
	}
	if count := strings.Count(a.logs.text(), "The default subscription was not set up"); count != 1 {
		t.Errorf("the log says %d times that the default subscription was not set up:\n%s", count, a.logs.text())
	}
}

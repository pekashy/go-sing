package config

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSingBoxConfig(t *testing.T) {
	accepted := map[string]string{
		"a plain config":             `{"log": {"level": "info"}, "outbounds": [{"type": "direct"}]}`,
		"one section is enough":      `{"inbounds": []}`,
		"line comments":              "{\n  // the log\n  \"log\": {}, # and more\n  \"route\": {}\n}",
		"block comments":             `{"log": /* quiet */ {"disabled": true}}`,
		"trailing commas":            `{"inbounds": [{"type": "tun",},], "outbounds": [],}`,
		"a byte order mark":          "\xef\xbb\xbf" + `{"dns": {}}`,
		"comment marks in strings":   `{"outbounds": [{"server": "https://example.com/a#b", "note": "/* not a comment */"}]}`,
		"an escaped quote in a text": `{"log": {"output": "C:\\logs\\\"box\".log"}, "route": {}}`,
	}
	for name, config := range accepted {
		if err := checkSingBoxConfig([]byte(config)); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}

	refused := map[string]string{
		"a web page":                   "<html><body>Sign in to this Wi-Fi network</body></html>",
		"an empty answer":              "",
		"a config cut off":             `{"log": {"level": "info"}, "inbounds": [`,
		"null":                         "null",
		"a list":                       `[{"log": {}}]`,
		"another service's JSON":       `{"error": "subscription expired"}`,
		"an empty object":              `{}`,
		"an unfinished block comment":  `{"log": {}} /* and then`,
		"a comment in place of a text": `{"log": // {} }`,
	}
	for name, answer := range refused {
		if err := checkSingBoxConfig([]byte(answer)); err == nil {
			t.Errorf("%s: accepted as a sing-box config", name)
		}
	}
}

// identityOf asks an open file: on Windows, what os.Stat returns looks the file up by its name only when it is compared.
func identityOf(t *testing.T, path string) os.FileInfo {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func newFetcher(t *testing.T) (fetcher *Fetcher, dir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), GoSingDataDir)
	return NewFetcherIn(dir), dir
}

func serve(t *testing.T, answer *string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(*answer))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestFetchConfigSavesOnlyAConfig(t *testing.T) {
	fetcher, dir := newFetcher(t)
	good := `{"log": {"level": "info"}, "outbounds": []}`
	answer := good
	url := serve(t, &answer)
	saved := func() string {
		data, _ := os.ReadFile(filepath.Join(dir, SingBoxConfigFile))
		return string(data)
	}

	if changed, err := fetcher.FetchConfig(url); err != nil || !changed {
		t.Fatalf("the first fetch: changed=%v, err=%v; want a change and no error", changed, err)
	}
	if saved() != good {
		t.Fatalf("config.json holds %q, want the server's answer as it came", saved())
	}

	if changed, err := fetcher.FetchConfig(url); err != nil || changed {
		t.Errorf("a fetch of the same config: changed=%v, err=%v; want no change and no error", changed, err)
	}

	answer = "<html>Sign in</html>"
	if changed, err := fetcher.FetchConfig(url); err == nil || changed {
		t.Errorf("a fetch of a web page: changed=%v, err=%v; want an error", changed, err)
	}
	if saved() != good {
		t.Errorf("the working config was replaced by %q", saved())
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(leftovers) > 0 {
		t.Errorf("temporary files were left behind: %v", leftovers)
	}
}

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

func TestSameConfigIsNotWrittenAgain(t *testing.T) {
	fetcher, dir := newFetcher(t)
	answer := `{"log": {"level": "info"}, "outbounds": []}`
	url := serve(t, &answer)
	if _, err := fetcher.FetchConfig(url); err != nil {
		t.Fatal(err)
	}
	before := identityOf(t, filepath.Join(dir, SingBoxConfigFile))
	if changed, err := fetcher.FetchConfig(url); err != nil || changed {
		t.Fatalf("a fetch of the same config: changed=%v, err=%v", changed, err)
	}
	if !os.SameFile(before, identityOf(t, filepath.Join(dir, SingBoxConfigFile))) {
		t.Errorf("config.json was replaced by a file with the same content")
	}
}

func TestAnswerThatIsAnErrorOrTooLargeIsRefused(t *testing.T) {
	fetcher, dir := newFetcher(t)
	config := `{"log": {"level": "info"}, "outbounds": []}`
	status, body := http.StatusOK, config
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer server.Close()
	t.Setenv(DeliveryConfigURLEnv, server.URL)
	padded := func(size int) string {
		return `{"log": {}, "note": "` + strings.Repeat("x", size-len(`{"log": {}, "note": ""}`)) + `"}`
	}

	status = http.StatusNotFound
	if _, err := fetcher.FetchConfig(server.URL); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("a config that came with status 404 was taken: %v", err)
	}
	if _, err := fetcher.FetchDeliveryConfig(context.Background()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("a delivery config that came with status 404 was taken: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, SingBoxConfigFile)); err == nil {
		t.Errorf("the answer with status 404 was saved as config.json")
	}

	status, body = http.StatusOK, padded(maxConfigSize)
	if _, err := fetcher.FetchConfig(server.URL); err != nil {
		t.Errorf("a config of exactly the largest size was refused: %v", err)
	}
	body = padded(maxConfigSize + 1)
	if _, err := fetcher.FetchConfig(server.URL); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a config one byte over the largest size was taken: %v", err)
	}
	if saved, _ := os.Stat(filepath.Join(dir, SingBoxConfigFile)); saved == nil || saved.Size() != maxConfigSize {
		t.Errorf("config.json is not the last config that was accepted")
	}

	body = padded(maxDeliverySize)
	if _, err := fetcher.FetchDeliveryConfig(context.Background()); err != nil {
		t.Errorf("a delivery config of exactly the largest size was refused: %v", err)
	}
	body = padded(maxDeliverySize + 1)
	if _, err := fetcher.FetchDeliveryConfig(context.Background()); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a delivery config one byte over the largest size was taken: %v", err)
	}
}

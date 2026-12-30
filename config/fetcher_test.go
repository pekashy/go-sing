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
	paddedDelivery := func(size int) string {
		delivery := `{"sing_box_version": "1.0", "sing_box_zip_url": "https://example.com/sing-box.zip", ` +
			`"sing_box_zip_sha256": "` + strings.Repeat("ab", 32) + `", "in_archive_exec_path": "sing-box.exe", "note": ""}`
		return strings.Replace(delivery, `"note": ""`, `"note": "`+strings.Repeat("x", size-len(delivery))+`"`, 1)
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

	body = paddedDelivery(maxDeliverySize)
	if _, err := fetcher.FetchDeliveryConfig(context.Background()); err != nil {
		t.Errorf("a delivery config of exactly the largest size was refused: %v", err)
	}
	body = paddedDelivery(maxDeliverySize + 1)
	if _, err := fetcher.FetchDeliveryConfig(context.Background()); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a delivery config one byte over the largest size was taken: %v", err)
	}
}

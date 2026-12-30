package config

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go-sing/delivery"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// heldServer answers only once the test lets it, as a slow subscription server does.
type heldServer struct {
	URL     string
	asked   chan struct{}
	release func()
}

func newHeldServer(t *testing.T, answer string) *heldServer {
	t.Helper()
	held := &heldServer{asked: make(chan struct{}, 10)}
	let := make(chan struct{})
	var once sync.Once
	held.release = func() { once.Do(func() { close(let) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		held.asked <- struct{}{}
		<-let
		w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	// Cleanups run last first: the server cannot close while an answer is held back.
	t.Cleanup(held.release)
	held.URL = server.URL
	return held
}

func (h *heldServer) waitAsked(t *testing.T) {
	t.Helper()
	select {
	case <-h.asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the server was not asked")
	}
}

func savedConfig(dir string) string {
	data, _ := os.ReadFile(filepath.Join(dir, SingBoxConfigFile))
	return string(data)
}

func TestOnlyHTTPSAddressesAreFetched(t *testing.T) {
	fetcher, dir := newFetcher(t)
	for _, address := range []string{"http://example.com/sub.json", "HTTP://203.0.113.7:8080/sub"} {
		if _, err := fetcher.FetchConfig(address); !errors.Is(err, errNotHTTPS) {
			t.Errorf("%s: got %v, want a refusal of http://", address, err)
		}
		if _, err := fetcher.ChangeSubscription(address); !errors.Is(err, errNotHTTPS) {
			t.Errorf("%s as the user's choice: got %v, want a refusal of http://", address, err)
		}
	}
	if _, err := fetcher.FetchConfig("file:///C:/Windows/win.ini"); err == nil {
		t.Errorf("a file: address was taken")
	}
	t.Setenv(DeliveryConfigURLEnv, "http://example.com/delivery.json")
	if _, err := fetcher.FetchDeliveryConfig(context.Background()); !errors.Is(err, errNotHTTPS) {
		t.Errorf("a delivery config at an http:// address: got %v, want a refusal", err)
	}
	if _, err := os.Stat(filepath.Join(dir, SingBoxConfigFile)); err == nil {
		t.Errorf("a config was saved")
	}

	// The tests' own servers are on this machine, which is no way for anyone else to get in.
	answer := `{"log": {}}`
	if _, err := fetcher.FetchConfig(serve(t, &answer)); err != nil {
		t.Errorf("a server on this machine was refused: %v", err)
	}
}

func TestRedirectThatLeavesHTTPSIsRefused(t *testing.T) {
	fetcher, dir := newFetcher(t)
	plain := `{"log": {"level": "info"}}`
	plainURL := serve(t, &plain)
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-http":
			http.Redirect(w, r, plainURL, http.StatusFound)
		case "/to-https":
			http.Redirect(w, r, "/config", http.StatusFound)
		case "/config":
			w.Write([]byte(`{"log": {"level": "warn"}}`))
		}
	}))
	defer secure.Close()
	fetcher.client.Transport = secure.Client().Transport

	if _, err := fetcher.FetchConfig(secure.URL + "/to-http"); !errors.Is(err, errNotHTTPS) {
		t.Errorf("a redirect from https:// to http:// was followed: %v", err)
	}
	if savedConfig(dir) != "" {
		t.Fatalf("the config behind the redirect was saved")
	}
	if _, err := fetcher.FetchConfig(secure.URL + "/to-https"); err != nil {
		t.Errorf("a redirect that stays with https:// was refused: %v", err)
	}
	if saved := savedConfig(dir); saved != `{"log": {"level": "warn"}}` {
		t.Errorf("config.json holds %q", saved)
	}
}

func TestConfigIsSavedWithoutAByteOrderMark(t *testing.T) {
	fetcher, dir := newFetcher(t)
	config := `{"log": {"level": "info"}, "outbounds": []}`
	answer := "\xef\xbb\xbf" + config
	url := serve(t, &answer)

	if changed, err := fetcher.FetchConfig(url); err != nil || !changed {
		t.Fatalf("changed=%v, err=%v", changed, err)
	}
	if saved := savedConfig(dir); saved != config {
		t.Errorf("config.json holds %q, want the config without the byte order mark, which sing-box refuses", saved)
	}
	if changed, err := fetcher.FetchConfig(url); err != nil || changed {
		t.Errorf("the same answer again: changed=%v, err=%v; want no change", changed, err)
	}
}

func TestChangeOfSubscriptionSavesConfigAndAddress(t *testing.T) {
	fetcher, dir := newFetcher(t)
	answer := `{"log": {}, "outbounds": [{"tag": "chosen"}]}`
	url := serve(t, &answer)

	if changed, err := fetcher.ChangeSubscription(url); err != nil || !changed {
		t.Fatalf("changed=%v, err=%v", changed, err)
	}
	settings, err := fetcher.LoadAppConfig()
	if err != nil || settings.SubscriptionURL != url || savedConfig(dir) != answer {
		t.Errorf("the settings are %+v (%v) and config.json holds %q", settings, err, savedConfig(dir))
	}
	if followed := fetcher.FollowedSubscription(); followed != url {
		t.Errorf("go-sing follows %q, want %q", followed, url)
	}
}

func TestLateAnswerToAnEarlierChoiceIsDropped(t *testing.T) {
	fetcher, dir := newFetcher(t)
	earlier := newHeldServer(t, `{"log": {}, "outbounds": [{"tag": "earlier"}]}`)
	later := `{"log": {}, "outbounds": [{"tag": "later"}]}`
	laterURL := serve(t, &later)

	result := make(chan error, 1)
	go func() {
		_, err := fetcher.ChangeSubscription(earlier.URL)
		result <- err
	}()
	earlier.waitAsked(t)
	if _, err := fetcher.ChangeSubscription(laterURL); err != nil {
		t.Fatal(err)
	}
	earlier.release()
	if err := <-result; !errors.Is(err, ErrSuperseded) {
		t.Errorf("the earlier choice's answer returned %v, want ErrSuperseded", err)
	}

	settings, _ := fetcher.LoadAppConfig()
	if saved := savedConfig(dir); saved != later || settings.SubscriptionURL != laterURL || fetcher.FollowedSubscription() != laterURL {
		t.Errorf("after the earlier answer came last, config.json holds %q and the saved subscription is %q; want the later one",
			saved, settings.SubscriptionURL)
	}
}

func TestWatcherTurnForThePreviousSubscriptionIsDropped(t *testing.T) {
	fetcher, dir := newFetcher(t)
	previous := newHeldServer(t, `{"log": {}, "outbounds": [{"tag": "previous"}]}`)
	if err := fetcher.SetSubscriptionURL(previous.URL); err != nil {
		t.Fatal(err)
	}
	chosen := `{"log": {}, "outbounds": [{"tag": "chosen"}]}`
	chosenURL := serve(t, &chosen)

	result := make(chan error, 1)
	go func() {
		_, err := fetcher.FetchConfig(previous.URL)
		result <- err
	}()
	previous.waitAsked(t)
	if _, err := fetcher.ChangeSubscription(chosenURL); err != nil {
		t.Fatal(err)
	}
	previous.release()
	if err := <-result; !errors.Is(err, ErrSuperseded) {
		t.Errorf("the watcher's turn for the previous subscription returned %v, want ErrSuperseded", err)
	}
	if saved := savedConfig(dir); saved != chosen {
		t.Errorf("config.json holds %q, want the chosen subscription's config", saved)
	}
}

func TestRefreshWaitsForTheChoiceOfTheUser(t *testing.T) {
	fetcher, dir := newFetcher(t)
	saved := `{"log": {}, "outbounds": [{"tag": "saved"}]}`
	savedURL := serve(t, &saved)
	if _, err := fetcher.ChangeSubscription(savedURL); err != nil {
		t.Fatal(err)
	}
	// The server holds back its first answer, which is the one to the user, and gives the later ones at once.
	chosen := `{"log": {}, "outbounds": [{"tag": "chosen"}]}`
	var requests atomic.Int32
	asked, let := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(asked)
			<-let
		}
		w.Write([]byte(chosen))
	}))
	defer server.Close()
	result := make(chan error, 1)
	go func() {
		_, err := fetcher.ChangeSubscription(server.URL)
		result <- err
	}()
	<-asked

	// Were it saved, config.json would hold the config of a subscription whose address is not saved, should the
	// user's request still fail.
	if _, err := fetcher.FetchConfig(fetcher.FollowedSubscription()); !errors.Is(err, ErrSuperseded) || savedConfig(dir) != saved {
		t.Errorf("a refresh while the user's choice was on its way returned %v, and config.json holds %q", err, savedConfig(dir))
	}
	close(let)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if settings, _ := fetcher.LoadAppConfig(); settings.SubscriptionURL != server.URL || savedConfig(dir) != chosen {
		t.Errorf("the saved subscription is %q and config.json holds %q", settings.SubscriptionURL, savedConfig(dir))
	}
}

func TestFailedChoiceLeavesTheSavedSubscriptionFollowed(t *testing.T) {
	fetcher, dir := newFetcher(t)
	working := `{"log": {}, "outbounds": [{"tag": "working"}]}`
	workingURL := serve(t, &working)
	if _, err := fetcher.ChangeSubscription(workingURL); err != nil {
		t.Fatal(err)
	}
	broken := "<html>Sign in</html>"
	if _, err := fetcher.ChangeSubscription(serve(t, &broken)); err == nil {
		t.Fatal("a web page was taken for a config")
	}
	if followed := fetcher.FollowedSubscription(); followed != workingURL {
		t.Fatalf("after a choice that failed go-sing follows %q, want the saved %q", followed, workingURL)
	}
	working = `{"log": {}, "outbounds": [{"tag": "working, changed"}]}`
	if changed, err := fetcher.FetchConfig(workingURL); err != nil || !changed || savedConfig(dir) != working {
		t.Errorf("the saved subscription is no longer kept up to date: changed=%v, err=%v", changed, err)
	}
}

func TestBuiltInDeliveryConfig(t *testing.T) {
	fetcher, _ := newFetcher(t)
	t.Setenv(DeliveryConfigURLEnv, "")
	built, err := fetcher.FetchDeliveryConfig(context.Background())
	if err != nil {
		t.Fatalf("the built-in delivery config: %v", err)
	}
	// The licence and a default subscription, which a build for friends may name, can be left out.
	for name, address := range map[string]string{
		"sing_box_zip_url":         built.SingBoxZipURL,
		"sing_box_license_file":    built.SingBoxLicenseFile,
		"default_subscription_url": built.DefaultSubscriptionURL,
	} {
		if address != "" && (!strings.HasPrefix(address, "https://") || checkAddress(address) != nil) {
			t.Errorf("%s is %q, want an https:// address", name, address)
		}
	}
}

func TestIncompleteDeliveryConfigIsRefused(t *testing.T) {
	whole := `{"sing_box_version": "1.0", "sing_box_zip_url": "https://example.com/sing-box.zip", ` +
		`"sing_box_zip_sha256": "` + strings.Repeat("0f", 32) + `", "in_archive_exec_path": "sing-box.exe"}`
	if _, err := parseDeliveryConfig([]byte(whole)); err != nil {
		t.Fatalf("a whole delivery config was refused: %v", err)
	}
	for name, answer := range map[string]string{
		"without a checksum":     strings.Replace(whole, strings.Repeat("0f", 32), "", 1),
		"with a short checksum":  strings.Replace(whole, strings.Repeat("0f", 32), strings.Repeat("0f", 20), 1),
		"with a checksum of MD5": strings.Replace(whole, strings.Repeat("0f", 32), strings.Repeat("0f", 16), 1),
		"without a version":      strings.Replace(whole, `"1.0"`, `""`, 1),
		"without an archive":     strings.Replace(whole, "https://example.com/sing-box.zip", "", 1),
		"an empty object":        "{}",
		"null":                   "null",
	} {
		if _, err := parseDeliveryConfig([]byte(answer)); err == nil {
			t.Errorf("a delivery config %s was taken", name)
		}
	}
}

// needNetwork skips a test that downloads from the internet unless GO_SING_NETWORK_TESTS is set.
func needNetwork(t *testing.T) {
	t.Helper()
	if os.Getenv("GO_SING_NETWORK_TESTS") == "" {
		t.Skip("downloads from the internet; set GO_SING_NETWORK_TESTS=1 to run it")
	}
}

func download(t *testing.T, address string) []byte {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %s", address, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// TestBuiltInArchiveMatchesItsChecksum downloads what a fresh go-sing would.
func TestBuiltInArchiveMatchesItsChecksum(t *testing.T) {
	needNetwork(t)
	built, err := parseDeliveryConfig(delivery.BuiltIn)
	if err != nil {
		t.Fatal(err)
	}
	archive := download(t, built.SingBoxZipURL)
	if sum := sha256.Sum256(archive); !strings.EqualFold(hex.EncodeToString(sum[:]), built.SingBoxZipSHA256) {
		t.Fatalf("%s has the SHA-256 %x, and the built-in delivery config says %s", built.SingBoxZipURL, sum, built.SingBoxZipSHA256)
	}
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, file := range reader.File {
		found = found || file.Name == built.InArchiveExecPath
	}
	if !found {
		t.Errorf("the archive holds no %s", built.InArchiveExecPath)
	}
	if license := download(t, built.SingBoxLicenseFile); !bytes.Contains(license, []byte("GNU")) {
		t.Errorf("%s does not look like sing-box's licence", built.SingBoxLicenseFile)
	}
}

// releasedDeliveryURL is where go-sing 1.1 and 1.2 fetch their delivery config from: a commit that no branch holds,
// which GitHub serves for as long as it keeps the commit.
const releasedDeliveryURL = "https://raw.githubusercontent.com/pekashy/go-sing/a311c5534eeda63ab8c7c82ecbec5861ff1e2538/delivery/delivery_config.json"

// TestDeliveryConfigOfEarlierReleasesIsServed fails once a go-sing 1.1 or 1.2 on a new PC can no longer install sing-box.
func TestDeliveryConfigOfEarlierReleasesIsServed(t *testing.T) {
	needNetwork(t)
	var released DeliveryConfig
	if err := json.Unmarshal(download(t, releasedDeliveryURL), &released); err != nil {
		t.Fatal(err)
	}
	if released.SingBoxZipURL == "" || released.InArchiveExecPath == "" || released.SingBoxVersion == "" {
		t.Errorf("the delivery config of go-sing 1.1 and 1.2 is incomplete: %+v", released)
	}
}

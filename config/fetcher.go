package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go-sing/delivery"
	"go-sing/internal/layout"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type DeliveryConfig struct {
	DefaultSubscriptionURL string `json:"default_subscription_url"`
	SingBoxLicenseFile     string `json:"sing_box_license_file"`
	SingBoxZipURL          string `json:"sing_box_zip_url"`
	// SingBoxZipSHA256 is the archive's SHA-256 in hexadecimal. go-sing unpacks no archive that differs from it:
	// the sing-box in the archive runs with administrator rights.
	SingBoxZipSHA256  string `json:"sing_box_zip_sha256"`
	SingBoxVersion    string `json:"sing_box_version"`
	InArchiveExecPath string `json:"in_archive_exec_path"`
}

// check refuses a delivery config that go-sing cannot install a sing-box from.
func (d *DeliveryConfig) check() error {
	for _, field := range []struct{ name, value string }{
		{"sing_box_version", d.SingBoxVersion},
		{"sing_box_zip_url", d.SingBoxZipURL},
		{"sing_box_zip_sha256", d.SingBoxZipSHA256},
		{"in_archive_exec_path", d.InArchiveExecPath},
	} {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("the delivery config names no %s", field.name)
		}
	}
	if sum, err := hex.DecodeString(d.SingBoxZipSHA256); err != nil || len(sum) != sha256.Size {
		return fmt.Errorf("the delivery config's sing_box_zip_sha256 is not a SHA-256 in hexadecimal: %q", d.SingBoxZipSHA256)
	}
	return nil
}

const (
	maxConfigSize   = 16 << 20
	maxDeliverySize = 1 << 20
)

// ErrSuperseded is the answer to a request for a subscription that the user has replaced by another one since.
var ErrSuperseded = errors.New("the user has asked for another subscription since")

// NotSavedError is a change of subscription whose config was saved, while its address could not be.
type NotSavedError struct{ Cause error }

func (e *NotSavedError) Error() string {
	return "could not save the subscription's address: " + e.Cause.Error()
}
func (e *NotSavedError) Unwrap() error { return e.Cause }

type Fetcher struct {
	client *http.Client
	// dir is empty for the folder that place names.
	dir string
	// place is where the go-sing that is running keeps its files, or placeErr why that cannot be told.
	place    layout.Layout
	placeErr error
	// mutex makes every change to app_config.json and config.json one step, and guards the fields below.
	mutex sync.Mutex
	// followed is the subscription whose answers may replace config.json: the saved one, or the one that the user
	// asked for last while that request is under way. Until followedKnown it is to be read from the settings.
	followed      string
	followedKnown bool
	// asked counts the user's requests for a subscription; the answer to one that a later one replaced is dropped.
	asked uint64
	// underWay counts the user's requests whose answer has not come yet: until it has, only they may save a config.
	underWay int
	// known is the settings as go-sing last read or saved them, which it saves again in place of a settings file that
	// becomes unreadable while it runs; it is nil until go-sing has read them.
	known *AppConfig
	// lost is true for the rest of the run once a settings file could not be read. damage keeps what was wrong with
	// it until reportDamage is there to tell the user.
	lost         bool
	damage       []string
	reportDamage func(string)
}

func NewFetcher() *Fetcher {
	fetcher := NewFetcherIn("")
	fetcher.place, fetcher.placeErr = layout.Current()
	return fetcher
}

// Layout is where the go-sing that is running keeps its files; a fetcher that a test made for a folder is that of
// a go-sing that was not installed.
func (f *Fetcher) Layout() layout.Layout {
	return f.place
}

// NewFetcherAt is NewFetcherIn for a go-sing whose program is where place says, as an installed one.
func NewFetcherAt(place layout.Layout, dir string) *Fetcher {
	fetcher := NewFetcherIn(dir)
	fetcher.place = place
	return fetcher
}

// NewFetcherIn is for tests, which must not touch the files of a go-sing that is in use.
func NewFetcherIn(dir string) *Fetcher {
	return &Fetcher{
		client: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: checkRedirect,
		},
		dir: dir,
	}
}

func (f *Fetcher) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	if err := checkAddress(url); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("the answer is larger than %d MiB", limit>>20)
	}
	return body, nil
}

// fetchConfig returns the config that the subscription at url answers with, without the byte order mark that
// sing-box would refuse it for.
func (f *Fetcher) fetchConfig(url string) ([]byte, error) {
	body, err := f.get(context.Background(), url, maxConfigSize)
	if err != nil {
		return nil, err
	}
	if err := checkSingBoxConfig(body); err != nil {
		return nil, err
	}
	return bytes.TrimPrefix(body, byteOrderMark), nil
}

// FetchConfig refreshes config.json from the subscription at url and reports whether config.json changed. An answer
// that is not a sing-box config is refused and changes nothing, and so is one that comes after the user chose
// another subscription, or while the user's choice is on its way: that returns ErrSuperseded.
func (f *Fetcher) FetchConfig(url string) (bool, error) {
	body, err := f.fetchConfig(url)
	if err != nil {
		return false, err
	}

	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.underWay > 0 {
		return false, ErrSuperseded
	}
	if followed, known := f.followedSubscription(); known && followed != "" && url != followed {
		return false, ErrSuperseded
	}
	return f.saveConfig(body)
}

// ChangeSubscription is the user's choice of the subscription at url: it fetches its config, and saves the config
// and the address in one step. It returns ErrSuperseded if the user chose again before the answer came, and a
// *NotSavedError if only the address could not be saved.
func (f *Fetcher) ChangeSubscription(url string) (bool, error) {
	f.mutex.Lock()
	f.asked++
	f.underWay++
	request := f.asked
	f.followed, f.followedKnown = url, true
	f.mutex.Unlock()

	body, err := f.fetchConfig(url)

	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.underWay--
	if request != f.asked {
		return false, ErrSuperseded
	}
	changed := false
	if err == nil {
		changed, err = f.saveConfig(body)
	}
	if err != nil {
		// Until a choice of the user's works, the saved subscription is the one that go-sing follows.
		f.followedKnown = false
		return false, err
	}
	if _, err := f.changeAppConfigLocked(func(appConfig *AppConfig) bool {
		saved := appConfig.SubscriptionURL != url
		appConfig.SubscriptionURL = url
		return saved
	}); err != nil {
		return changed, &NotSavedError{err}
	}
	return changed, nil
}

// FollowedSubscription is the subscription whose config go-sing keeps up to date, or "" for none.
func (f *Fetcher) FollowedSubscription() string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	followed, _ := f.followedSubscription()
	return followed
}

// followedSubscription is for a caller that holds the mutex; it is not known while the settings cannot be read.
func (f *Fetcher) followedSubscription() (string, bool) {
	if !f.followedKnown {
		settings, err := f.loadAppConfig()
		if err != nil {
			return "", false
		}
		f.followed, f.followedKnown = settings.SubscriptionURL, true
	}
	return f.followed, true
}

// saveConfig is for a caller that holds the mutex.
func (f *Fetcher) saveConfig(body []byte) (bool, error) {
	configPath, err := f.ConfigPath()
	if err != nil {
		return false, err
	}
	if current, err := os.ReadFile(configPath); err == nil && bytes.Equal(current, body) {
		return false, nil
	}
	if err := writeFileAtomically(configPath, body); err != nil {
		return false, fmt.Errorf("failed to save config: %w", err)
	}
	return true, nil
}

// FetchDeliveryConfig returns the delivery config that go-sing was built with, unless the build or the environment
// names one on a web server.
func (f *Fetcher) FetchDeliveryConfig(ctx context.Context) (*DeliveryConfig, error) {
	body := delivery.BuiltIn
	if url := deliveryConfigURL(); url != "" {
		fetched, err := f.get(ctx, url, maxDeliverySize)
		if err != nil {
			return nil, err
		}
		body = fetched
	}
	return parseDeliveryConfig(body)
}

func parseDeliveryConfig(body []byte) (*DeliveryConfig, error) {
	var deliveryConfig DeliveryConfig
	if err := json.Unmarshal(bytes.TrimPrefix(body, byteOrderMark), &deliveryConfig); err != nil {
		return nil, fmt.Errorf("failed to parse JSON: %w", err)
	}
	if err := deliveryConfig.check(); err != nil {
		return nil, err
	}
	return &deliveryConfig, nil
}

func deliveryConfigURL() string {
	if url := os.Getenv(DeliveryConfigURLEnv); url != "" {
		return url
	}
	return DeliveryConfigURL
}

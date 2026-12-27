package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type AppConfig struct {
	SubscriptionURL       string `json:"subscription_url"`
	CurrentSingBoxVersion string `json:"current_sing_box_version"`
}

type DeliveryConfig struct {
	DefaultSubscriptionURL string `json:"default_subscription_url"`
	SingBoxLicenseFile     string `json:"sing_box_license_file"`
	SingBoxZipURL          string `json:"sing_box_zip_url"`
	SingBoxVersion         string `json:"sing_box_version"`
	InArchiveExecPath      string `json:"in_archive_exec_path"`
}

const (
	maxConfigSize   = 16 << 20
	maxDeliverySize = 1 << 20
)

type Fetcher struct {
	client *http.Client
	// dir is empty for the folder go-sing-data beside go-sing.exe.
	dir string
	// mutex makes every change to app_config.json and config.json one step.
	mutex sync.Mutex
}

func NewFetcher() *Fetcher {
	return NewFetcherIn("")
}

// NewFetcherIn is for tests, which must not touch the files of a go-sing that is in use.
func NewFetcherIn(dir string) *Fetcher {
	return &Fetcher{
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		dir: dir,
	}
}

func (f *Fetcher) get(ctx context.Context, url string, limit int64) ([]byte, error) {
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

// FetchConfig reports whether config.json changed; an answer that is not a
// sing-box config is refused and changes nothing.
func (f *Fetcher) FetchConfig(url string) (bool, error) {
	body, err := f.get(context.Background(), url, maxConfigSize)
	if err != nil {
		return false, err
	}
	if err := checkSingBoxConfig(body); err != nil {
		return false, err
	}

	f.mutex.Lock()
	defer f.mutex.Unlock()

	configPath, err := f.GetConfigPath()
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

func (f *Fetcher) DataDir() (string, error) {
	dir := f.dir
	if dir == "" {
		execPath, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("failed to get executable path: %w", err)
		}
		dir = filepath.Join(filepath.Dir(execPath), GoSingDataDir)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("failed to create data directory: %w", err)
	}
	return dir, nil
}

func (f *Fetcher) GetConfigPath() (string, error) {
	dir, err := f.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, SingBoxConfigFile), nil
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

// AdoptDefaultSubscriptionURL saves url as the subscription if none is saved,
// and reports whether it did.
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

func (f *Fetcher) FetchDeliveryConfig(ctx context.Context) (*DeliveryConfig, error) {
	body, err := f.get(ctx, deliveryConfigURL(), maxDeliverySize)
	if err != nil {
		return nil, err
	}

	var deliveryConfig DeliveryConfig
	if err := json.Unmarshal(body, &deliveryConfig); err != nil {
		return nil, fmt.Errorf("failed to parse JSON: %w", err)
	}
	return &deliveryConfig, nil
}

func deliveryConfigURL() string {
	if url := os.Getenv(DeliveryConfigURLEnv); url != "" {
		return url
	}
	return DeliveryConfigURL
}

// writeFileAtomically replaces a file in one step, so that a crash or a full
// disk leaves either the old content or the new, never a part.
func writeFileAtomically(path string, data []byte) error {
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = renameOver(temporary, path)
	}
	if err != nil {
		os.Remove(temporary)
	}
	return err
}

// renameOver retries for a moment: Windows refuses to replace a file that
// another program, a virus scanner for one, has open just then.
func renameOver(from, to string) error {
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

var errNotAConfig = errors.New("the server's answer is not a sing-box config")

var configSections = []string{"log", "dns", "ntp", "certificate", "endpoints", "inbounds", "outbounds", "route", "services", "experimental"}

// checkSingBoxConfig tells a config from what a broken server or a Wi-Fi login
// page sends in its place.
func checkSingBoxConfig(data []byte) error {
	var document map[string]json.RawMessage
	if err := json.Unmarshal(asStrictJSON(data), &document); err != nil {
		return fmt.Errorf("%w: %v", errNotAConfig, err)
	}
	for _, section := range configSections {
		if _, present := document[section]; present {
			return nil
		}
	}
	return fmt.Errorf("%w: it has none of a config's sections", errNotAConfig)
}

// asStrictJSON drops what sing-box's config reader accepts beyond JSON: a byte
// order mark, comments, and a comma before a closing bracket.
func asStrictJSON(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	strict := make([]byte, 0, len(data))
	inString := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		switch {
		case inString:
			strict = append(strict, c)
			if c == '\\' && i+1 < len(data) {
				i++
				strict = append(strict, data[i])
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
			strict = append(strict, c)
		case c == '#', c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i+1 < len(data) && data[i+1] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			end := bytes.Index(data[i+2:], []byte("*/"))
			if end < 0 {
				return append(strict, data[i:]...)
			}
			i += end + 3
			strict = append(strict, ' ')
		case c == '}' || c == ']':
			last := len(bytes.TrimRight(strict, " \t\r\n")) - 1
			if last >= 0 && strict[last] == ',' {
				strict[last] = ' '
			}
			strict = append(strict, c)
		default:
			strict = append(strict, c)
		}
	}
	return strict
}

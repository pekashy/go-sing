package config

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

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

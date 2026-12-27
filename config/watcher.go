package config

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type Logger interface {
	Log(message string)
}

type Watcher struct {
	fetcher   *Fetcher
	logger    Logger
	onChange  func()
	url       string
	ctx       context.Context
	cancel    context.CancelFunc
	mutex     sync.RWMutex
	isRunning bool
	lastError string
}

// NewConfigWatcher makes a watcher that calls onChange whenever it has saved a
// config that differs from the one before.
func NewConfigWatcher(fetcher *Fetcher, logger Logger, onChange func()) *Watcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &Watcher{
		fetcher:  fetcher,
		logger:   logger,
		onChange: onChange,
		ctx:      ctx,
		cancel:   cancel,
	}
}

func (w *Watcher) Start() {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	if w.isRunning {
		return
	}

	w.isRunning = true
	go w.watchLoop()
}

func (w *Watcher) Stop() {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	if !w.isRunning {
		return
	}

	w.logger.Log("Config watcher stopped")
	w.cancel()
	w.isRunning = false
}

func (w *Watcher) UpdateURL(url string) {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	if url != "" && w.url != url {
		w.logger.Log(fmt.Sprintf("Watching sing-box config: %s", url))
	}

	w.url = url
}

func (w *Watcher) watchLoop() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			w.checkAndUpdateConfig()
		case <-w.ctx.Done():
			return
		}
	}
}

func (w *Watcher) checkAndUpdateConfig() {
	w.mutex.RLock()
	url := w.url
	w.mutex.RUnlock()

	if url == "" {
		return
	}

	changed, err := w.fetcher.FetchConfig(url)
	if err != nil {
		// One line for an outage, not one for each minute of it.
		if message := err.Error(); message != w.lastError {
			w.lastError = message
			w.logger.Log("Config watcher: Error fetching config - " + message)
		}
		return
	}
	w.lastError = ""
	if changed {
		w.logger.Log("Config watcher: the subscription's config has changed and was saved")
		w.onChange()
	}
}

package config

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// watchInterval is how often the watcher asks the subscription for its config; tests shorten it.
var watchInterval = time.Minute

type Logger interface {
	Log(message string)
}

// Watcher keeps config.json up to date with the subscription that the fetcher follows.
type Watcher struct {
	fetcher   *Fetcher
	logger    Logger
	onChange  func()
	interval  time.Duration
	ctx       context.Context
	cancel    context.CancelFunc
	mutex     sync.Mutex
	isRunning bool
	// watching is the subscription that the log last named.
	watching string
	// lastError belongs to the goroutine of watchLoop.
	lastError string
}

func NewWatcher(fetcher *Fetcher, logger Logger, onChange func()) *Watcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &Watcher{
		fetcher:  fetcher,
		logger:   logger,
		onChange: onChange,
		interval: watchInterval,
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

// UpdateURL tells the log which subscription is watched now; which one that is, the fetcher knows.
func (w *Watcher) UpdateURL(url string) {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	if url != "" && w.watching != url {
		w.logger.Log(fmt.Sprintf("Watching sing-box config: %s", url))
	}
	w.watching = url
}

func (w *Watcher) watchLoop() {
	ticker := time.NewTicker(w.interval)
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
	url := w.fetcher.FollowedSubscription()
	if url == "" {
		return
	}

	changed, err := w.fetcher.FetchConfig(url)
	if errors.Is(err, ErrSuperseded) {
		// The user chose another subscription while the answer was on its way; the next turn asks that one.
		return
	}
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

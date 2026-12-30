package config

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lines struct {
	mutex sync.Mutex
	said  []string
}

func (l *lines) Log(message string) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.said = append(l.said, message)
}

func (l *lines) count(part string) int {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	n := 0
	for _, line := range l.said {
		if strings.Contains(line, part) {
			n++
		}
	}
	return n
}

func (l *lines) all() string {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return strings.Join(l.said, "\n")
}

// subscription is a subscription server whose answer and status the test changes, and which counts its requests.
type subscription struct {
	URL    string
	mutex  sync.Mutex
	answer string
	status int
	asked  atomic.Int32
}

func newSubscription(t *testing.T, answer string) *subscription {
	t.Helper()
	s := &subscription{answer: answer, status: http.StatusOK}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.asked.Add(1)
		s.mutex.Lock()
		answer, status := s.answer, s.status
		s.mutex.Unlock()
		w.WriteHeader(status)
		w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	s.URL = server.URL
	return s
}

func (s *subscription) set(answer string, status int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.answer, s.status = answer, status
}

func soon(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func startWatcher(t *testing.T, fetcher *Fetcher) (*Watcher, *lines, *atomic.Int32) {
	t.Helper()
	defer func(interval time.Duration) { watchInterval = interval }(watchInterval)
	watchInterval = 10 * time.Millisecond
	log := &lines{}
	var changes atomic.Int32
	watcher := NewWatcher(fetcher, log, func() { changes.Add(1) })
	watcher.Start()
	t.Cleanup(watcher.Stop)
	return watcher, log, &changes
}

func TestWatcherKeepsTheConfigUpToDate(t *testing.T) {
	fetcher, dir := newFetcher(t)
	first := `{"log": {}, "outbounds": [{"tag": "first"}]}`
	sub := newSubscription(t, first)
	if err := fetcher.SetSubscriptionURL(sub.URL); err != nil {
		t.Fatal(err)
	}
	_, log, changes := startWatcher(t, fetcher)

	soon(t, "the first config should be saved", func() bool { return savedConfig(dir) == first })
	asked := sub.asked.Load()
	soon(t, "the subscription should be asked again", func() bool { return sub.asked.Load() > asked+2 })
	if changes.Load() != 1 || log.count("has changed") != 1 {
		t.Errorf("a config that stayed the same was announced as a change %d times; the log:\n%s", changes.Load(), log.all())
	}

	second := `{"log": {}, "outbounds": [{"tag": "second"}]}`
	sub.set(second, http.StatusOK)
	soon(t, "the changed config should be saved", func() bool { return savedConfig(dir) == second })
	soon(t, "the change should be announced", func() bool { return changes.Load() == 2 })
}

func TestWatcherFollowsTheSubscriptionThatTheUserChose(t *testing.T) {
	fetcher, dir := newFetcher(t)
	previous := newSubscription(t, `{"log": {}, "outbounds": [{"tag": "previous"}]}`)
	if err := fetcher.SetSubscriptionURL(previous.URL); err != nil {
		t.Fatal(err)
	}
	startWatcher(t, fetcher)
	soon(t, "the previous subscription should be watched", func() bool { return previous.asked.Load() > 0 })

	chosenConfig := `{"log": {}, "outbounds": [{"tag": "chosen"}]}`
	chosen := newSubscription(t, chosenConfig)
	if _, err := fetcher.ChangeSubscription(chosen.URL); err != nil {
		t.Fatal(err)
	}
	asked := chosen.asked.Load()
	soon(t, "the chosen subscription should be watched", func() bool { return chosen.asked.Load() > asked+2 })

	// What the previous subscription says now must not get into config.json, as a request on its way might.
	previous.set(`{"log": {}, "outbounds": [{"tag": "previous, changed"}]}`, http.StatusOK)
	before := previous.asked.Load()
	asked = chosen.asked.Load()
	soon(t, "the watcher should carry on", func() bool { return chosen.asked.Load() > asked+2 })
	if later := previous.asked.Load(); later > before+1 {
		t.Errorf("the previous subscription was asked %d more times after the user chose another", later-before)
	}
	if saved := savedConfig(dir); saved != chosenConfig {
		t.Errorf("config.json holds %q, want the chosen subscription's config", saved)
	}
}

func TestWatcherLogsAnOutageOnce(t *testing.T) {
	fetcher, _ := newFetcher(t)
	sub := newSubscription(t, "Service Unavailable")
	sub.set("Service Unavailable", http.StatusServiceUnavailable)
	if err := fetcher.SetSubscriptionURL(sub.URL); err != nil {
		t.Fatal(err)
	}
	_, log, _ := startWatcher(t, fetcher)

	soon(t, "the subscription should be asked again and again", func() bool { return sub.asked.Load() > 5 })
	if n := log.count("Error fetching config"); n != 1 {
		t.Errorf("an outage was logged %d times, want once; the log:\n%s", n, log.all())
	}

	sub.set(`{"log": {}}`, http.StatusOK)
	asked := sub.asked.Load()
	soon(t, "the subscription should answer again", func() bool { return sub.asked.Load() > asked+1 })
	sub.set("Service Unavailable", http.StatusServiceUnavailable)
	soon(t, "the next outage should be logged", func() bool { return log.count("Error fetching config") == 2 })
}

func TestWatcherWithoutASubscriptionAsksNobody(t *testing.T) {
	fetcher, _ := newFetcher(t)
	sub := newSubscription(t, `{"log": {}}`)
	watcher, log, _ := startWatcher(t, fetcher)
	time.Sleep(100 * time.Millisecond)
	if sub.asked.Load() != 0 {
		t.Errorf("a subscription that nobody chose was asked")
	}

	watcher.UpdateURL(sub.URL)
	watcher.UpdateURL(sub.URL)
	if n := log.count("Watching sing-box config: " + sub.URL); n != 1 {
		t.Errorf("the subscription was announced %d times, want once", n)
	}
	watcher.Stop()
	watcher.Stop()
	if n := log.count("Config watcher stopped"); n != 1 {
		t.Errorf("the watcher's end was logged %d times, want once", n)
	}
}

package supervisor

import (
	"strings"
	"sync"
	"time"
)

// StartedLine is what sing-box says once it is up.
const StartedLine = "sing-box started"

// deviceRefused begins sing-box's report that it could not make its network device: Windows refuses a new one for a
// while after a sing-box that had one was ended by force.
const deviceRefused = "configure tun interface:"

var (
	firstRestartPause = 2 * time.Second
	restartLimit      = 90 * time.Second
)

// sayings keeps what one sing-box said that tells whether to start it again.
type sayings struct {
	mu      sync.Mutex
	started bool
	refused bool
}

func (s *sayings) hear(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = s.started || strings.Contains(line, StartedLine)
	s.refused = s.refused || strings.Contains(line, deviceRefused)
}

// refusedBeforeUp tells a sing-box that ended before it was up because it could not make its network device.
func (s *sayings) refusedBeforeUp() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused && !s.started
}

type restarts struct {
	began time.Time
	pause time.Duration
}

// next doubles the pause at each start, and says false once a start would come after the limit.
func (r *restarts) next(now time.Time) (time.Duration, bool) {
	if r.pause == 0 {
		r.pause = firstRestartPause
	} else {
		r.pause *= 2
	}
	return r.pause, now.Add(r.pause).Sub(r.began) <= restartLimit
}

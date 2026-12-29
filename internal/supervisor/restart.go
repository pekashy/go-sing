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
	// slowRefusal tells Windows' refusal, after which sing-box gives up at 15 seconds, from a quicker failure.
	slowRefusal = 10 * time.Second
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
	quick bool
}

// next doubles the pause at each start, and says false once a start would come after the limit. A sing-box that
// failed quicker than Windows refuses a device has another cause, which is worth one more start only.
func (r *restarts) next(now time.Time, lasted time.Duration) (time.Duration, bool) {
	if lasted < slowRefusal {
		if r.quick {
			return 0, false
		}
		r.quick = true
	}
	if r.pause == 0 {
		r.pause = firstRestartPause
	} else {
		r.pause *= 2
	}
	return r.pause, now.Add(r.pause).Sub(r.began) <= restartLimit
}

// rest waits out the pause and says whether to start sing-box again; a Stop that comes as the pause ends wins.
func rest(stop <-chan struct{}, pause time.Duration) bool {
	select {
	case <-stop:
		return false
	case <-time.After(pause):
	}
	select {
	case <-stop:
		return false
	default:
		return true
	}
}

package supervisor

import "sync"

const outboxCapacity = 2000

// outbox holds the lines that go-sing has not taken yet, and drops the oldest
// when go-sing reads too slowly: a sing-box that has to wait with its log output
// stops carrying traffic.
type outbox struct {
	mu      sync.Mutex
	lines   []string
	skipped int
	closed  bool
	wake    chan struct{}
}

func newOutbox() *outbox {
	return &outbox{wake: make(chan struct{}, 1)}
}

func (o *outbox) add(line string) {
	o.mu.Lock()
	if len(o.lines) >= outboxCapacity {
		drop := len(o.lines) - outboxCapacity + 1
		o.lines = o.lines[drop:]
		o.skipped += drop
	}
	o.lines = append(o.lines, line)
	o.mu.Unlock()
	o.signal()
}

func (o *outbox) close() {
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
	o.signal()
}

func (o *outbox) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// take waits until there are lines or the outbox is closed, and returns the
// lines together with the number of lines that were dropped before them.
func (o *outbox) take() (lines []string, skipped int, more bool) {
	for {
		o.mu.Lock()
		lines, skipped, closed := o.lines, o.skipped, o.closed
		o.lines, o.skipped = nil, 0
		o.mu.Unlock()
		if len(lines) > 0 || skipped > 0 {
			return lines, skipped, true
		}
		if closed {
			return nil, 0, false
		}
		<-o.wake
	}
}

package supervisor

import (
	"slices"
	"testing"
	"time"
)

func TestSayings(t *testing.T) {
	refused := "FATAL[0015] start service: start inbound/tun[tun-in]: configure tun interface: Cannot create a file when that file already exists."
	for _, test := range []struct {
		lines []string
		want  bool
	}{
		{[]string{"WARN inbound/tun[tun-in]: open interface take too much time to finish!", refused}, true},
		{[]string{"INFO[0000] sing-box started (0.31s)", refused}, false},
		{[]string{"FATAL[0000] start service: initialize outbound[0]: unknown type"}, false},
		{nil, false},
	} {
		said := &sayings{}
		for _, line := range test.lines {
			said.hear(line)
		}
		if got := said.refusedBeforeUp(); got != test.want {
			t.Errorf("after %q: got %v, want %v", test.lines, got, test.want)
		}
	}
}

func TestRestartsArePacedAndLimited(t *testing.T) {
	began := time.Unix(1000, 0)
	// Each sing-box takes 15 seconds to give up, as on Windows 10.
	r, now := restarts{began: began}, began.Add(15*time.Second)
	var pauses []time.Duration
	for {
		pause, ok := r.next(now)
		if !ok {
			break
		}
		pauses = append(pauses, pause)
		now = now.Add(pause + 15*time.Second)
	}
	if want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}; !slices.Equal(pauses, want) {
		t.Errorf("the pauses were %v, want %v", pauses, want)
	}
}

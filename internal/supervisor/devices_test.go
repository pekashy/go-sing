package supervisor

import (
	"strings"
	"testing"
	"time"
)

func TestWaitForDevices(t *testing.T) {
	limit, poll, exists := deviceLimit, devicePoll, deviceExists
	t.Cleanup(func() { deviceLimit, devicePoll, deviceExists = limit, poll, exists })
	// Only the device that stays may meet the limit, however slowly the machine runs.
	deviceLimit, devicePoll = time.Minute, time.Millisecond

	// looks counts down the looks that still find each device.
	looks := map[string]int{}
	deviceExists = func(name string) bool {
		if looks[name] > 0 {
			looks[name]--
			return true
		}
		return false
	}
	wait := func(names []string, stop chan struct{}) (bool, []string) {
		var notes []string
		ok := waitForDevices(names, stop, func(text string) { notes = append(notes, text) })
		return ok, notes
	}

	if ok, notes := wait([]string{"gosing1"}, nil); !ok || len(notes) != 0 {
		t.Errorf("with no device left: got %v and the notes %q, want true and none", ok, notes)
	}
	if ok, notes := wait(nil, nil); !ok || len(notes) != 0 {
		t.Errorf("with no device named: got %v and the notes %q, want true and none", ok, notes)
	}

	looks["gosing1"] = 5
	if ok, notes := wait([]string{"other", "gosing1"}, nil); !ok || len(notes) != 2 ||
		!strings.Contains(notes[0], "gosing1") || !strings.Contains(notes[1], "gosing1 was gone") || looks["gosing1"] != 0 {
		t.Errorf("with a device that goes after five looks: got %v and the notes %q, with %d looks left", ok, notes, looks["gosing1"])
	}

	looks["gosing1"] = 1 << 30
	deviceLimit = 200 * time.Millisecond
	began := time.Now()
	if ok, notes := wait([]string{"gosing1"}, nil); !ok || len(notes) != 2 || !strings.Contains(notes[1], "still there after") {
		t.Errorf("with a device that stays: got %v and the notes %q", ok, notes)
	}
	if waited := time.Since(began); waited < deviceLimit {
		t.Errorf("with a device that stays, the wait ended after %v, before the limit of %v", waited, deviceLimit)
	}

	// The first poll already finds only the second device, so the note at the limit names it however late that comes.
	looks["first"], looks["second"] = 1, 1<<30
	if ok, notes := wait([]string{"first", "second"}, nil); !ok || len(notes) != 2 || !strings.Contains(notes[1], "second is still there after") {
		t.Errorf("with one device that goes and one that stays: got %v and the notes %q", ok, notes)
	}

	stop := make(chan struct{})
	close(stop)
	if ok, notes := wait([]string{"gosing1"}, stop); ok || len(notes) != 1 {
		t.Errorf("with go-sing asking to stop: got %v and the notes %q, want false and one note", ok, notes)
	}
}

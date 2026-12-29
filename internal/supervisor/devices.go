package supervisor

import (
	"fmt"
	"net"
	"time"
)

var (
	// deviceLimit is how long a start waits for the network device of a sing-box that was ended by force;
	// Windows took up to 50 seconds to take such a device away in the end-to-end tests.
	deviceLimit  = 90 * time.Second
	devicePoll   = 250 * time.Millisecond
	deviceExists = func(name string) bool {
		_, err := net.InterfaceByName(name)
		return err == nil
	}
)

// Windows takes the device of a sing-box that was ended by force away only a while later, and until then no sing-box can make one of the same name.
func waitForDevices(names []string, stop <-chan struct{}, note func(string)) bool {
	left := func() string {
		for _, name := range names {
			if deviceExists(name) {
				return name
			}
		}
		return ""
	}
	name := left()
	if name == "" {
		return true
	}
	began := time.Now()
	note(fmt.Sprintf("[The network device %s of an earlier sing-box is still there; sing-box starts once Windows has taken it away]", name))
	for {
		select {
		case <-stop:
			return false
		case <-time.After(devicePoll):
		}
		current := left()
		if current == "" {
			note(fmt.Sprintf("[The network device %s was gone after %v]", name, time.Since(began).Round(time.Second)))
			return true
		}
		name = current
		if time.Since(began) >= deviceLimit {
			note(fmt.Sprintf("[The network device %s is still there after %v; sing-box starts all the same]", name, deviceLimit))
			return true
		}
	}
}

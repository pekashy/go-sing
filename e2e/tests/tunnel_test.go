//go:build windows

package e2e

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests in this file run the real sing-box, with a config shaped like the one
// users get, and send real traffic through the network device it creates.

// fetch makes one HTTP request on a connection of its own, so that every request
// has to be routed afresh.
func fetch(address string, timeout time.Duration) (string, error) {
	body, _, err := fetchFrom(address, timeout)
	return body, err
}

// fetchFrom also gives the local address of the request's connection; none means that no connection was made.
func fetchFrom(address string, timeout time.Duration) (body, local string, err error) {
	request, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return "", "", err
	}
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { local = info.Conn.LocalAddr().String() }}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(request.WithContext(httptrace.WithClientTrace(request.Context(), trace)))
	if err != nil {
		return "", local, err
	}
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	return string(content), local, err
}

func tunnelDeviceExists() bool {
	_, err := net.InterfaceByName(tunInterface)
	return err == nil
}

type tunnelScenario struct {
	*scenario
	tunnel *Tunnel
	app    *App
}

func newTunnelScenario(t *testing.T, elevated bool) *tunnelScenario {
	t.Helper()
	s := newScenario(t, elevated)
	tunnel, err := newTunnel()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tunnel.Close)
	// A sing-box that was ended by force gives up its network device a while later, and until then no other can make one of that name.
	s.eventually("the network device of an earlier scenario should be gone", 90*time.Second, func() (bool, string) {
		return !tunnelDeviceExists(), "the device " + tunInterface + " still exists"
	})
	if body, err := fetch("http://"+tunnelWeb+"/", scaled(3*time.Second)); err == nil {
		t.Fatalf("the address that should exist only behind the VPN answers without it: %q", body)
	}
	return &tunnelScenario{scenario: s, tunnel: tunnel, app: s.installedWith(realSingBox, tunnel.SingBoxConfig())}
}

func (ts *tunnelScenario) waitTrafficFlows() {
	ts.t.Helper()
	ts.eventually("a request to an address that exists only behind the VPN should succeed", 45*time.Second, func() (bool, string) {
		body, err := fetch("http://"+tunnelWeb+"/", scaled(5*time.Second))
		if err != nil {
			return false, err.Error()
		}
		return strings.HasPrefix(body, ts.tunnel.Greeting), "the answer was " + body
	})
}

var singBoxLogLine = regexp.MustCompile(`(\w+) \[(\d+) ([^\]]*)\] (.*)$`)

// storyOf gives what sing-box's log has of the connection that came from that address.
func (ts *tunnelScenario) storyOf(local string) []string {
	log, _ := os.ReadFile(filepath.Join(ts.dataDir, "logs", "sing-box.log"))
	lines := strings.Split(strings.ReplaceAll(string(log), "\r", ""), "\n")
	number := ""
	for _, line := range lines {
		if parts := singBoxLogLine.FindStringSubmatch(line); parts != nil && strings.HasSuffix(parts[4], " from "+local) {
			number = parts[2]
		}
	}
	var story []string
	for _, line := range lines {
		// sing-box starts every line about a connection with the connection's number and age.
		if parts := singBoxLogLine.FindStringSubmatch(line); parts != nil && parts[2] == number && len(story) < 6 {
			story = append(story, fmt.Sprintf("%s at %s: %.160s", parts[1], parts[3], parts[4]))
		}
	}
	return story
}

// wayOf says how far a failed request got; local is where its connection came from, and before where the last good one did.
func (ts *tunnelScenario) wayOf(local, before string) string {
	said := func(story []string) string {
		if len(story) == 0 {
			return "nothing"
		}
		return strings.Join(story, " | ")
	}
	if local != "" {
		return "its connection from " + local + " was made, and of it sing-box's log has: " + said(ts.storyOf(local))
	}
	host, port, err := net.SplitHostPort(before)
	if err != nil {
		return "its connection was never made"
	}
	// Windows gives new connections port numbers in turn, so the lost one's port is among those after the last good one's.
	from, _ := strconv.Atoi(port)
	var story []string
	for next := from + 1; next <= from+6; next++ {
		story = append(story, ts.storyOf(net.JoinHostPort(host, strconv.Itoa(next)))...)
	}
	return "its connection was never made; of the six ports after " + before + ", where the request before it came from, sing-box's log has: " + said(story)
}

func (ts *tunnelScenario) waitTunnelGone() {
	ts.t.Helper()
	ts.waitNoSingBox("sing-box should be gone")
	ts.eventually("the VPN's network device should be gone", 20*time.Second, func() (bool, string) {
		return !tunnelDeviceExists(), "the device " + tunInterface + " still exists"
	})
	ts.eventually("the address behind the VPN should be out of reach again", 20*time.Second, func() (bool, string) {
		body, err := fetch("http://"+tunnelWeb+"/", scaled(3*time.Second))
		return err != nil, "it still answers: " + body
	})
}

func TestTunnelCarriesTraffic(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		ts := newTunnelScenario(t, elevated)
		app, tunnel := ts.app, ts.tunnel

		app.mustPress("start")
		app.waitRunning()
		ts.waitTrafficFlows()
		if tunnel.ConnectCount(tunnelWeb) == 0 {
			t.Errorf("the request was answered, but not by way of sing-box's outbound")
		}
		if !tunnelDeviceExists() {
			t.Errorf("there is no network device called %s", tunInterface)
		}
		if running := ts.singBoxes(); len(running) != 1 || !running[0].Elevated {
			t.Errorf("want one elevated sing-box, got %+v", running)
		}

		// A name that only the DNS server behind the VPN knows.
		name := "site-" + randomToken() + "." + tunnelDomain
		body, err := fetch("http://"+name+":"+tunnelWebPort+"/", scaled(15*time.Second))
		if err != nil || !strings.HasPrefix(body, tunnel.Greeting) {
			t.Errorf("request by name: got %q, %v", body, err)
		}
		if !strings.Contains(strings.Join(tunnel.Queries(), " "), name) {
			t.Errorf("the name was not looked up through the VPN")
		}

		state := app.waitForLog("sing-box started", 20*time.Second)
		if strings.Contains(state.Logs, "\x1b") || strings.Contains(state.Logs, "[36m") {
			t.Errorf("the log window shows terminal colour codes:\n%s", indent(lastLines(state.Logs, 6)))
		}
		ts.pictureAlways()

		app.mustPress("stop")
		ts.waitTunnelGone()
		if state := app.waitStopped(); strings.Contains(state.Logs, "was ended") {
			t.Errorf("the real sing-box did not shut down when asked and had to be ended:\n%s", indent(lastLines(state.Logs, 6)))
		}
	})
}

func TestTunnelSurvivesManyConnections(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		ts := newTunnelScenario(t, elevated)
		ts.app.mustPress("start")
		ts.app.waitRunning()
		ts.waitTrafficFlows()

		// If go-sing reads sing-box's log lines too slowly, sing-box blocks on writing them and stops carrying traffic.
		const requests = 250
		limit := scaled(120 * time.Second)
		reachedBefore := ts.tunnel.ConnectCount(tunnelWeb)
		started := time.Now()
		lost, before := 0, ""
		for i := 1; i <= requests; i++ {
			body, local, err := fetchFrom("http://"+tunnelWeb+"/", scaled(15*time.Second))
			if err != nil || !strings.HasPrefix(body, ts.tunnel.Greeting) {
				var cause *url.Error
				if errors.As(err, &cause) {
					err = cause.Err
				}
				what := fmt.Sprintf("request %d of %d through the VPN failed after %v: %q, %v; %d requests reached the far side",
					i, requests, time.Since(started).Round(time.Second), body, err, ts.tunnel.ConnectCount(tunnelWeb)-reachedBefore)
				way := ts.wayOf(local, before)
				// Windows 10 now and then loses one connection right after the tunnel has come up; a tunnel that has stopped loses the next one too.
				if _, err := fetch("http://"+tunnelWeb+"/", scaled(5*time.Second)); err != nil {
					t.Fatalf("%s, and one more request failed too: %v; %s", what, err, way)
				}
				if lost++; lost > 2 {
					t.Fatalf("%s; it is the third request that was lost, although one more went through each time; %s", what, way)
				}
				ts.note("%s, and one more request went through; %s", what, way)
			} else {
				before = local
			}
			if time.Since(started) > limit {
				t.Fatalf("the VPN slowed to a crawl: %d of %d requests took %v", i, requests, time.Since(started).Round(time.Second))
			}
		}
		t.Logf("%d requests through the VPN took %v", requests, time.Since(started).Round(time.Millisecond))
		if ok, detail := ts.app.responsive(); !ok {
			t.Error(detail)
		}

		ts.app.mustPress("stop")
		ts.waitTunnelGone()
	})
}

func TestTunnelComesBackAfterRestart(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		ts := newTunnelScenario(t, elevated)
		for round := 1; round <= 2; round++ {
			ts.eventually(fmt.Sprintf("round %d: Start should be usable", round), 20*time.Second, func() (bool, string) {
				return ts.app.press("start"), "it stays disabled"
			})
			ts.app.waitRunning()
			ts.waitTrafficFlows()
			ts.app.mustPress("stop")
			ts.waitTunnelGone()
			ts.app.waitStopped()
		}
	})
}

func testQuitTakesTheTunnelDown(t *testing.T, fromTray bool) {
	modes(t, func(t *testing.T, elevated bool) {
		ts := newTunnelScenario(t, elevated)
		ts.app.mustPress("start")
		ts.app.waitRunning()
		ts.waitTrafficFlows()

		ts.app.quit(fromTray)
		ts.app.waitExit(30 * time.Second)
		ts.waitTunnelGone()
	})
}

func TestQuitButtonTakesTheTunnelDown(t *testing.T) { testQuitTakesTheTunnelDown(t, false) }
func TestTrayQuitTakesTheTunnelDown(t *testing.T)   { testQuitTakesTheTunnelDown(t, true) }

func TestKillingGoSingTakesTheTunnelDown(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		ts := newTunnelScenario(t, elevated)
		ts.app.mustPress("start")
		ts.app.waitRunning()
		ts.waitTrafficFlows()

		ts.app.kill()
		ts.waitTunnelGone()
	})
}

func TestConfigRejectedBySingBoxIsReported(t *testing.T) {
	modes(t, func(t *testing.T, elevated bool) {
		s := newScenario(t, elevated)
		// A subscription can serve a config that this sing-box version does not accept.
		app := s.installedWith(realSingBox, `{"log": {"level": "info"}, "inbounds": [{"type": "no-such-inbound", "tag": "in"}]}`)

		app.mustPress("start")
		app.waitForLog("no-such-inbound", 30*time.Second)
		s.waitNoSingBox("sing-box should have ended by itself")
		app.waitStopped()
		app.assertNoConnectionClaimed("sing-box refused the config")
	})
}

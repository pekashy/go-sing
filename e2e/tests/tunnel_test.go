//go:build windows

package e2e

import (
	"bytes"
	"encoding/json"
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

func fetchFrom(address string, timeout time.Duration) (body, local string, err error) {
	request, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return "", "", err
	}
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { local = info.Conn.LocalAddr().String() }}
	transport := &http.Transport{}
	// For a minute after sing-box was the first to close a connection, it drops a new one from the same port, so this side closes first, and Windows then keeps the port back.
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: timeout, Transport: transport}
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
	if _, gone := s.wait(90*time.Second, func() (bool, string) { return !tunnelDeviceExists(), "" }); !gone || pretended("device", t) {
		s.endRunOnSpoiledMachine("the network device "+tunInterface, false)
	}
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

// sing-box does not wait for Windows to finish the network device that it has just made, and ends when it sets the device up too early.
const deviceNotReady = "configure tun interface: Element not found"

func (ts *tunnelScenario) start() {
	ts.t.Helper()
	ts.startBy(func() { ts.app.mustPress("start") })
}

func (ts *tunnelScenario) startBy(press func()) {
	ts.t.Helper()
	for try := 1; ; try++ {
		logs := ts.app.logs()
		failures, ended := strings.Count(logs, deviceNotReady), sessionEndings(logs)
		press()
		// go-sing starts sing-box again for up to 90 seconds while Windows refuses it a network device.
		state := ts.app.waitForState("the window should show the VPN as running, or go-sing should say why not", 150*time.Second, func(state State) (bool, string) {
			start, stop := state.Button("start"), state.Button("stop")
			running := start.Text == connected && !start.Enabled && stop.Enabled
			failed := start.Enabled && !stop.Enabled && sessionEndings(state.Logs) > ended
			return running || failed, fmt.Sprintf("Start reads %q and enabled=%v, Stop enabled=%v", start.Text, start.Enabled, stop.Enabled)
		})
		if state.Button("stop").Enabled {
			return
		}
		// The log view keeps only its newest lines, so older failures can drop out of the count.
		if strings.Count(state.Logs, deviceNotReady) <= failures ||
			!strings.Contains(state.Logs[strings.LastIndex(state.Logs, deviceNotReady):], "Error starting VPN") {
			ts.t.Fatalf("go-sing did not bring the VPN up; its log ends:\n%s", indent(lastLines(state.Logs, 14)))
		}
		if try == 3 {
			ts.t.Fatalf("sing-box ended by itself at each of %d tries: %s", try, deviceNotReady)
		}
		ts.note("sing-box ended by itself at try %d (%s), go-sing reported it, and Start is pressed again", try, deviceNotReady)
	}
}

var singBoxLogLine = regexp.MustCompile(`(\d\d:\d\d:\d\d) (\w+) \[(\d+) ([^\]]*)\] (.*)$`)

func (ts *tunnelScenario) storyOf(local string) []string {
	log, _ := os.ReadFile(filepath.Join(ts.dataDir, "logs", "sing-box.log"))
	lines := strings.Split(strings.ReplaceAll(string(log), "\r", ""), "\n")
	number := ""
	for _, line := range lines {
		if parts := singBoxLogLine.FindStringSubmatch(line); parts != nil && strings.HasSuffix(parts[5], " from "+local) {
			number = parts[3]
		}
	}
	var story []string
	for _, line := range lines {
		// sing-box starts every line about a connection with the connection's number and age.
		if parts := singBoxLogLine.FindStringSubmatch(line); parts != nil && parts[3] == number && len(story) < 6 {
			story = append(story, fmt.Sprintf("%s %s after %s: %.160s", parts[1], parts[2], parts[4], parts[5]))
		}
	}
	return story
}

func (ts *tunnelScenario) wayOf(lost, lastGood string) string {
	said := func(story []string) string {
		if len(story) == 0 {
			return " nothing"
		}
		return "\n" + strings.Join(story, "\n")
	}
	if lost != "" {
		return "its connection from " + lost + " was made, and of it sing-box's log has:" + said(ts.storyOf(lost))
	}
	host, port, err := net.SplitHostPort(lastGood)
	if err != nil {
		return "its connection was never made"
	}
	// Windows gives new connections port numbers in turn, and a port that sing-box has not let go of is where a connection is lost.
	from, _ := strconv.Atoi(port)
	var story []string
	for next := from + 1; next <= from+6; next++ {
		story = append(story, ts.storyOf(net.JoinHostPort(host, strconv.Itoa(next)))...)
	}
	return "its connection was never made; of connections from the six ports after " + lastGood + ", where the request before it came from, sing-box's log has:" + said(story)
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

		ts.start()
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
		ts.start()
		ts.waitTrafficFlows()

		// If go-sing reads sing-box's log lines too slowly, sing-box blocks on writing them and stops carrying traffic.
		const requests = 250
		limit := scaled(120 * time.Second)
		reachedBefore := ts.tunnel.ConnectCount(tunnelWeb)
		started := time.Now()
		lastGood := ""
		for i := 1; i <= requests; i++ {
			began := time.Now()
			body, local, err := fetchFrom("http://"+tunnelWeb+"/", scaled(15*time.Second))
			if err != nil || !strings.HasPrefix(body, ts.tunnel.Greeting) {
				var cause *url.Error
				if errors.As(err, &cause) {
					err = cause.Err
				}
				t.Fatalf("request %d of %d through the VPN, begun at %s, failed after %v: %q, %v; %d requests reached the far side; %s",
					i, requests, began.Format("15:04:05"), time.Since(began).Round(time.Millisecond), body, err,
					ts.tunnel.ConnectCount(tunnelWeb)-reachedBefore, ts.wayOf(local, lastGood))
			}
			lastGood = local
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
			ts.startBy(func() {
				ts.eventually(fmt.Sprintf("round %d: Start should be usable", round), 20*time.Second, func() (bool, string) {
					return ts.app.press("start"), "it stays disabled"
				})
			})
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
		ts.start()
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
		ts.start()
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

// TestSubscriptionWithAByteOrderMark is about a subscription that a Windows editor saved as "UTF-8 with BOM". sing-box
// refuses a config that begins with that mark, so go-sing has to save the config without it.
func TestSubscriptionWithAByteOrderMark(t *testing.T) {
	ts := newTunnelScenario(t, false)
	// Without the spaces of the config that is installed already, so that only a saved answer passes the check below.
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(ts.tunnel.SingBoxConfig())); err != nil {
		t.Fatal(err)
	}
	config := compact.String()
	subscription := ts.serveSubscription("with-mark", "\xef\xbb\xbf"+config)

	ts.app.typeURL(subscription)
	ts.app.mustPress("Update Config")
	ts.eventually("config.json should hold the subscription's config without the mark", 20*time.Second, func() (bool, string) {
		saved := ts.readData("config.json")
		return saved == config, fmt.Sprintf("it holds %d bytes that begin with %q", len(saved), saved[:min(len(saved), 12)])
	})

	ts.start()
	ts.waitTrafficFlows()
	ts.app.mustPress("stop")
	ts.waitTunnelGone()
	ts.app.waitStopped()
}

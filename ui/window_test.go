package ui

import (
	"go-sing/vpn"
	"testing"
)

func TestStartButton(t *testing.T) {
	cases := []struct {
		state      vpn.State
		singBox    vpn.Availability
		haveConfig bool
		label      string
		enabled    bool
	}{
		{vpn.Stopped, vpn.Checking, false, "Initializing...", false},
		{vpn.Stopped, vpn.Checking, true, "Initializing...", false},
		{vpn.Stopped, vpn.Missing, false, "Downloading...", false},
		{vpn.Stopped, vpn.Missing, true, "Downloading...", false},
		{vpn.Stopped, vpn.NoDataFolder, false, "No Data Folder", false},
		{vpn.Stopped, vpn.NoDataFolder, true, "No Data Folder", false},
		// An installed go-sing whose sing-box.exe is gone downloads none.
		{vpn.Stopped, vpn.Damaged, false, "Reinstall go-sing", false},
		{vpn.Stopped, vpn.Damaged, true, "Reinstall go-sing", false},
		{vpn.Stopped, vpn.Installed, false, "No Config", false},
		{vpn.Stopped, vpn.Installed, true, "Start", true},
	}
	// A session's state comes before that of the files: a sing-box.exe or a config that goes missing does not end a VPN that runs.
	for _, session := range []struct {
		state vpn.State
		label string
	}{{vpn.Starting, "Starting..."}, {vpn.Running, "Connected"}, {vpn.Stopping, "Stopping..."}} {
		for _, singBox := range []vpn.Availability{vpn.Checking, vpn.Missing, vpn.Installed, vpn.NoDataFolder, vpn.Damaged} {
			for _, haveConfig := range []bool{false, true} {
				cases = append(cases, struct {
					state      vpn.State
					singBox    vpn.Availability
					haveConfig bool
					label      string
					enabled    bool
				}{session.state, singBox, haveConfig, session.label, false})
			}
		}
	}
	if len(cases) != 4*5*2 {
		t.Fatalf("%d cases, want every combination", len(cases))
	}

	for _, c := range cases {
		asked := false
		label, enabled := startButton(vpn.Status{State: c.state, SingBox: c.singBox}, func() bool {
			asked = true
			return c.haveConfig
		})
		if label != c.label || enabled != c.enabled {
			t.Errorf("state %d, sing-box %d, config %v: the button reads %q, enabled %v; want %q, enabled %v",
				c.state, c.singBox, c.haveConfig, label, enabled, c.label, c.enabled)
		}
		// Looking for the config reads the disk, and every change of the status draws the button anew.
		if wanted := c.state == vpn.Stopped && c.singBox == vpn.Installed; asked != wanted {
			t.Errorf("state %d, sing-box %d: the config was looked for: %v, want %v", c.state, c.singBox, asked, wanted)
		}
	}
}

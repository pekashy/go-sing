package vpn

import (
	"fmt"
	"go-sing/internal/supervisor"
)

var goSingSingBoxes = supervisor.GoSingSingBoxes

// LookAfterSingBox reports the sing-boxes that an earlier go-sing left running, and then keeps sing-box installed.
func (c *Controller) LookAfterSingBox() {
	// The installer runs sing-box to check it, which the report would take for a leftover.
	c.reportLeftovers()
	c.KeepSingBoxInstalled()
}

// reportLeftovers tells the user about a sing-box that an earlier go-sing left running, because the window shows
// the VPN as stopped while that sing-box may carry all traffic.
func (c *Controller) reportLeftovers() {
	if c.dataErr != nil {
		return
	}
	for _, running := range goSingSingBoxes(c.singBoxPath()) {
		c.logger.Log(fmt.Sprintf("A sing-box that an earlier go-sing started is still running: %s (pid %d). Start ends it and starts a new one.",
			running.Path, running.PID))
	}
}

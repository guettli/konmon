package checks

import "time"

// SetNodeReboots gives checks which use "node-boots" when the Nodes (by
// name) rebooted: when konmon saw a new boot ID, oldest first. Without it
// (nil) ctx.nodeReboots returns null.
func (s *Snapshot) SetNodeReboots(reboots map[string][]time.Time) {
	if reboots == nil {
		reboots = map[string][]time.Time{}
	}
	s.nodeReboots = reboots
}

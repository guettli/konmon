package checks

import "time"

// FsStats is the usage of a filesystem as the kubelet reports it. Fields it
// does not report are nil.
type FsStats struct {
	UsedBytes      *uint64
	CapacityBytes  *uint64
	AvailableBytes *uint64
	Inodes         *uint64
	InodesUsed     *uint64
	InodesFree     *uint64
}

// NodeDisk is the usage of the disks of a Node: Root is the filesystem of
// the kubelet (nodefs), Image the one of the container images (imagefs);
// Image is nil if the kubelet does not report it, or if it is the same
// filesystem as Root; Root is nil if the kubelet reports no numbers. Used
// is capacity minus available, as the kubelet counts for eviction.
type NodeDisk struct {
	Node string
	Time time.Time
	Root *FsStats
	// Image is nil if it is Root.
	Image *FsStats
	// Stale: the kubelet could not be asked for a while; these are the
	// last known numbers.
	Stale bool
}

// SetNodeDisks gives checks which use "volume-stats" the usage of the disks
// of the Nodes, by Node name. complete: every kubelet was asked
// successfully. Without SetNodeDisks, for a Node without stats if not
// complete, or for stale stats, ctx.nodeDisk throws and the previous
// findings stay.
func (s *Snapshot) SetNodeDisks(disks map[string]NodeDisk, complete bool) {
	if disks == nil {
		disks = map[string]NodeDisk{}
	}
	s.nodeDisks = disks
	s.nodeDisksComplete = complete
}

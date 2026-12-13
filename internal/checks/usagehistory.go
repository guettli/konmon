package checks

import "time"

// WorkloadKey names a workload as konmon attributes container usage to it
// (see usage.Owner): Deployment, StatefulSet, DaemonSet, ...
type WorkloadKey struct {
	Namespace, Kind, Name string
}

// WorkloadUsage is the use of the containers of a workload over the last
// UsageHistoryWindow, from the hourly usage buckets of the database.
type WorkloadUsage struct {
	// Since: the start of the first hour with samples.
	Since time.Time
	// Containers by name.
	Containers map[string]ContainerHistory
}

// ContainerHistory is the use of one container of a workload, over all
// its Pods.
type ContainerHistory struct {
	// Hours with samples.
	Hours int
	// CPU: the 95th percentile of the hourly average use, in cores.
	CPU float64
	// CPUMax: the highest single sample, in cores.
	CPUMax float64
	// MemoryPeak: the highest working set seen, in bytes.
	MemoryPeak int64
}

// UsageHistoryWindow is how far ctx.usageHistory looks back.
const UsageHistoryWindow = 7 * 24 * time.Hour

// SetUsageHistory gives checks which use "usage-history" the use of the
// containers of the workloads. Without it ctx.usageHistory returns null
// (no database).
func (s *Snapshot) SetUsageHistory(h map[WorkloadKey]WorkloadUsage) {
	if h == nil {
		h = map[WorkloadKey]WorkloadUsage{}
	}
	s.usageHistory = h
}

// SetUsageHistoryFailed: the usage history could not be read;
// ctx.usageHistory throws, so the previous findings are kept.
func (s *Snapshot) SetUsageHistoryFailed() {
	s.usageHistoryFailed = true
}

package monitor

import (
	"context"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/usage"
)

// usageHistoryRefresh is how often the usage history is read again: it
// changes by hourly buckets, and reading a week of them takes a while.
const usageHistoryRefresh = 15 * time.Minute

// readUsageHistory returns the use of the workloads over the last
// checks.UsageHistoryWindow, read from the store at most every
// usageHistoryRefresh. If it cannot be read, the last one is used for up
// to an hour.
func (m *Monitor) readUsageHistory(ctx context.Context, now time.Time) (map[checks.WorkloadKey]checks.WorkloadUsage, error) {
	if m.usageHistory != nil && now.Sub(m.usageHistoryAt) < usageHistoryRefresh && !now.Before(m.usageHistoryAt) {
		return m.usageHistory, nil
	}
	buckets, err := m.store.Usage(ctx, now.Add(-checks.UsageHistoryWindow), "")
	if err != nil {
		if m.usageHistory != nil && now.Sub(m.usageHistoryAt) < time.Hour {
			return m.usageHistory, nil
		}
		return nil, err
	}
	m.usageHistory, m.usageHistoryAt = usage.History(buckets), now
	return m.usageHistory, nil
}

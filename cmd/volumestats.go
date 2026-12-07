package cmd

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/usage"
	"github.com/guettli/konmon/internal/volumestats"
)

// defaultVolumeStatsNodeSelector skips virtual kubelets (Liqo,
// virtual-kubelet): they do not serve the summary API, and the volumes of
// their Pods belong to another cluster.
const defaultVolumeStatsNodeSelector = "liqo.io/type!=virtual-node,type!=virtual-kubelet"

// volumeStatsNodes lists the Nodes whose kubelets are asked.
func volumeStatsNodes(ctx context.Context, core corev1client.CoreV1Interface, selector string) ([]string, error) {
	list, err := core.Nodes().List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list.Items))
	for i := range list.Items {
		names = append(names, list.Items[i].Name)
	}
	return names, nil
}

// updateVolumeStats reads the summaries of all selected Nodes once and logs
// Nodes which start or stop failing (failing is updated).
func updateVolumeStats(ctx context.Context, c *volumestats.Collector, core corev1client.CoreV1Interface, selector string,
	failing map[string]bool, log *slog.Logger,
) {
	nodes, err := volumeStatsNodes(ctx, core, selector)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		c.ListFailed(err)
		if !failing[""] {
			log.Warn("cannot list Nodes for volume stats (needs list on nodes); the volume usage is not checked", "err", err)
		}
		failing[""] = true
		return
	}
	if failing[""] {
		log.Info("listing Nodes for volume stats again")
		delete(failing, "")
	}
	failed := c.Update(ctx, nodes, time.Now())
	if ctx.Err() != nil {
		return
	}
	for _, n := range slices.Sorted(maps.Keys(failed)) {
		if !failing[n] {
			log.Warn("cannot read volume stats from the kubelet; its volumes are not checked",
				"node", n, "err", failed[n])
			failing[n] = true
		}
	}
	for n := range failing {
		if _, still := failed[n]; n != "" && !still {
			log.Info("reading volume stats from the kubelet again", "node", n)
			delete(failing, n)
		}
	}
}

// trendWindow: the growth of a volume is a line through the samples of
// this long.
const trendWindow = 72 * time.Hour

// volumeHistory stores the volume stats (the last sample of every hour,
// written every 10 minutes) and keeps the trends computed from them.
// record is called from one goroutine; withTrends from any.
type volumeHistory struct {
	st *store.Store
	// uidOf returns the UID of a PVC ("" if not known): a PVC recreated
	// under the same name starts a new line.
	uidOf func(checks.VolumeKey) string

	failing bool // only used by record

	mu       sync.Mutex
	trends   map[checks.VolumeKey]checks.VolumeTrend
	computed time.Time
}

// historyEvery: how often the stats are stored and the trends computed.
const historyEvery = 10 * time.Minute

// record stores the current stats of c and recomputes the trends, every
// historyEvery. Errors are logged once.
func (h *volumeHistory) record(ctx context.Context, c *volumestats.Collector, now time.Time, log *slog.Logger) {
	if now.Sub(h.lastComputed()) < historyEvery {
		return
	}
	stats, _ := c.Stats(now)
	err := h.st.Update(ctx, func(tx *store.Tx) error { return tx.AddVolumeUsage(now, stats, h.uidOf) })
	if err == nil {
		var samples []store.VolumeSample
		if samples, err = h.st.VolumeUsage(ctx, now.Add(-trendWindow)); err == nil {
			trends := volumestats.Trends(samples, now, trendWindow)
			h.mu.Lock()
			h.trends, h.computed = trends, now
			h.mu.Unlock()
		}
	}
	switch {
	case ctx.Err() != nil:
	case err != nil && !h.failing:
		log.Warn("cannot store volume usage; the growth of volumes is not known", "err", err)
		h.failing = true
	case err == nil && h.failing:
		log.Info("storing volume usage again")
		h.failing = false
	}
}

func (h *volumeHistory) lastComputed() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.computed
}

// withTrends returns stats with the trends of their PVCs.
func (h *volumeHistory) withTrends(stats map[checks.VolumeKey]checks.VolumeStats) map[checks.VolumeKey]checks.VolumeStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Trends which could not be recomputed for an hour are not current.
	if len(h.trends) == 0 || stats == nil || time.Since(h.computed) > time.Hour {
		return stats
	}
	out := make(map[checks.VolumeKey]checks.VolumeStats, len(stats))
	for k, v := range stats {
		if t, ok := h.trends[k]; ok {
			v.Trend = &t
		}
		out[k] = v
	}
	return out
}

// collectVolumeStats updates c every interval until ctx is done, and
// records the stats in h (if not nil). It never returns an error: a kubelet
// which cannot be asked is logged.
func collectVolumeStats(ctx context.Context, c *volumestats.Collector, h *volumeHistory, core corev1client.CoreV1Interface, selector string,
	interval time.Duration, log *slog.Logger,
) error {
	failing := map[string]bool{}
	update := func() {
		updateVolumeStats(ctx, c, core, selector, failing, log)
		if h != nil && ctx.Err() == nil {
			h.record(ctx, c, time.Now(), log)
		}
	}
	update()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			update()
		}
	}
}

// volumeStatsFunc returns the stats of c for the monitor, with the trends
// of h (if not nil); nil if c is nil.
func volumeStatsFunc(c *volumestats.Collector, h *volumeHistory) func(time.Time) (map[checks.VolumeKey]checks.VolumeStats, bool) {
	if c == nil {
		return nil
	}
	if h == nil {
		return c.Stats
	}
	return func(now time.Time) (map[checks.VolumeKey]checks.VolumeStats, bool) {
		stats, complete := c.Stats(now)
		return h.withTrends(stats), complete
	}
}

// nodeDisksFunc returns the node disks of c for the monitor; nil if c is
// nil.
func nodeDisksFunc(c *volumestats.Collector) func(time.Time) (map[string]checks.NodeDisk, bool) {
	if c == nil {
		return nil
	}
	return c.NodeDisks
}

// containerUsageFunc returns the usage of l for the monitor; nil if l is nil.
func containerUsageFunc(l *usage.Latest) func(time.Time) (map[checks.PodKey]checks.PodUsage, bool) {
	if l == nil {
		return nil
	}
	return l.Usage
}

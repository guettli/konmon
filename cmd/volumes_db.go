package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/volumestats"
)

// dbMaxAge: in a database, the newest sample of a PVC older than this is
// not current (konmon run stopped, or the volume is not mounted any more).
const dbMaxAge = 2 * time.Hour

// volumeStatsFromDB reads the newest stats of every volume from the
// database of konmon run, with their trends: for 'konmon volumes --db',
// which needs no access to the kubelets. newest is the time of the newest
// sample.
func volumeStatsFromDB(ctx context.Context, path string, now time.Time) (stats map[checks.VolumeKey]checks.VolumeStats, newest time.Time, err error) {
	st, err := store.OpenExisting(ctx, path)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = st.Close() }()
	samples, err := st.VolumeUsage(ctx, now.Add(-trendWindow))
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(samples) == 0 {
		newest, err := st.NewestVolumeSample(ctx)
		if err != nil {
			return nil, time.Time{}, err
		}
		if !newest.IsZero() {
			return nil, newest, fmt.Errorf("the newest volume usage in the database is from %s: is konmon run running?", newest.UTC().Format(time.RFC3339))
		}
		return nil, time.Time{}, errors.New("the database has no volume usage: konmon run stores it (since the release which added the growth of volumes) while a check uses volume-stats")
	}
	for _, s := range samples {
		if s.At.After(newest) {
			newest = s.At
		}
	}
	trends := volumestats.Trends(samples, now, trendWindow)
	stats = map[checks.VolumeKey]checks.VolumeStats{}
	for _, s := range samples {
		k := checks.VolumeKey{Namespace: s.Namespace, PVC: s.PVC}
		if newest.Sub(s.At) > dbMaxAge {
			continue
		}
		if old, ok := stats[k]; ok && !s.At.After(old.Time) {
			continue
		}
		v := s.Stats
		if t, ok := trends[k]; ok {
			v.Trend = &t
		}
		stats[k] = v
	}
	return stats, newest, nil
}

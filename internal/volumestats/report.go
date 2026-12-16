package volumestats

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

// TrendWindow: the growth of a volume is a line through the samples of
// this window.
const TrendWindow = 72 * time.Hour

// DBMaxAge: in a database, the newest sample of a PVC older than this is
// not current (konmon run stopped, or the volume is not mounted any more).
const DBMaxAge = 2 * time.Hour

// StatsFromDB reads the newest stats of every volume from the database of
// konmon run, with their trends: for 'konmon volumes --db' and 'konmon
// web', which need no access to the kubelets. newest is the time of the
// newest sample.
func StatsFromDB(ctx context.Context, st *store.Store, now time.Time) (stats map[checks.VolumeKey]checks.VolumeStats, newest time.Time, err error) {
	samples, err := st.VolumeUsage(ctx, now.Add(-TrendWindow))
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
		return nil, time.Time{}, ErrNoVolumeUsage
	}
	for _, s := range samples {
		if s.At.After(newest) {
			newest = s.At
		}
	}
	trends := Trends(samples, now, TrendWindow)
	stats = map[checks.VolumeKey]checks.VolumeStats{}
	for _, s := range samples {
		k := checks.VolumeKey{Namespace: s.Namespace, PVC: s.PVC}
		if newest.Sub(s.At) > DBMaxAge {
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

// ErrNoVolumeUsage: the database has no volume usage at all.
var ErrNoVolumeUsage = errors.New("the database has no volume usage: konmon run stores it (since the release which added the growth of volumes) while a check uses volume-stats")

// FreePercent is the free part like df: available / (used + available),
// so blocks reserved for root do not count as free.
func FreePercent(used, free, total *uint64) *float64 {
	var p float64
	switch {
	case used != nil && free != nil && *used+*free > 0:
		p = 100 * float64(*free) / float64(*used+*free)
	case free != nil && total != nil && *total > 0:
		p = 100 * float64(*free) / float64(*total)
	case used != nil && total != nil && *total > 0:
		// No available bytes reported (over-full): what is left of total.
		if *used < *total {
			p = 100 * float64(*total-*used) / float64(*total)
		}
	default:
		return nil
	}
	return &p
}

// Lowest returns the lower of two percentages, of space and of inodes:
// full is full; nil if both are unknown.
func Lowest(a, b *float64) *float64 {
	if a == nil || b != nil && *b < *a {
		return b
	}
	return a
}

// NodeFilesystem: the PV is a directory on the node's filesystem, made by
// a provisioner like local-path (the same rule as pvc-almost-full).
func NodeFilesystem(pv *corev1.PersistentVolume) bool {
	if pv == nil || (pv.Spec.Local == nil && pv.Spec.HostPath == nil) {
		return false
	}
	switch pv.Annotations["pv.kubernetes.io/provisioned-by"] {
	case "rancher.io/local-path", "openebs.io/local":
		return true
	}
	return false
}

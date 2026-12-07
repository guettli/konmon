package volumestats

import (
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

// Trend needs samples over this long (at least minSamples): less says
// little about how fast a volume fills.
const (
	minSpan    = 24 * time.Hour
	minSamples = 6
)

// Trends fits a straight line (least squares) through the used bytes of
// the samples of every PVC since now-window. The time when it is full
// starts from the newest sample's available bytes. PVCs with too little
// history have no trend.
func Trends(samples []store.VolumeSample, now time.Time, window time.Duration) map[checks.VolumeKey]checks.VolumeTrend {
	type point struct {
		at        time.Time
		used      float64
		available *uint64
	}
	byPVC := map[checks.VolumeKey][]point{}
	for _, s := range samples {
		if s.At.Before(now.Add(-window)) || s.At.After(now) || s.Stats.UsedBytes == nil {
			continue
		}
		k := checks.VolumeKey{Namespace: s.Namespace, PVC: s.PVC}
		byPVC[k] = append(byPVC[k], point{s.At, float64(*s.Stats.UsedBytes), s.Stats.AvailableBytes})
	}
	out := map[checks.VolumeKey]checks.VolumeTrend{}
	for k, pts := range byPVC {
		first, last := pts[0], pts[0]
		for _, p := range pts {
			if p.at.Before(first.at) {
				first = p
			}
			if p.at.After(last.at) {
				last = p
			}
		}
		if len(pts) < minSamples || last.at.Sub(first.at) < minSpan {
			continue
		}
		// x in days since the first sample.
		var sx, sy, sxx, sxy float64
		n := float64(len(pts))
		for _, p := range pts {
			x := p.at.Sub(first.at).Hours() / 24
			sx += x
			sy += p.used
			sxx += x * x
			sxy += x * p.used
		}
		den := n*sxx - sx*sx
		if den == 0 {
			continue
		}
		t := checks.VolumeTrend{BytesPerDay: (n*sxy - sx*sy) / den, Since: first.at}
		if t.BytesPerDay > 0 && last.available != nil {
			days := float64(*last.available) / t.BytesPerDay
			// Beyond 100 years is "not in sight".
			if days < 36500 {
				t.FullAt = last.at.Add(time.Duration(days * 24 * float64(time.Hour)))
			}
		}
		out[k] = t
	}
	return out
}

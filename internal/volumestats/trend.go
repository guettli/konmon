package volumestats

import (
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

const (
	// A trend needs samples over this long (at least minSamples): less
	// says little about how fast a volume fills.
	minSpan    = 24 * time.Hour
	minSamples = 6
	// minR2: the line must explain the samples this well for a full date.
	// A one-off copy (a step: R² ≤ 0.75 over the window), a sawtooth of
	// log rotation, or a database whose use goes up and down is no growth
	// to extrapolate.
	minR2 = 0.9
	// recent: the volume must still grow in this last part of the window
	// (at least half as fast as in the whole window), so a volume which
	// grew and then stopped (retention reached) has no full date.
	recent = 24 * time.Hour
)

type point struct {
	at        time.Time
	used      float64
	available *uint64
}

// Trends fits a straight line (least squares) through the used bytes of
// the samples of every PVC since now-window: the growth per day. A full
// date is set only if the growth is steady (the line explains the samples,
// R² ≥ 0.9) and goes on (the last day grew at least half as fast); it
// starts from the newest
// sample's available bytes. Only the samples of the newest PVC of a name
// count (by UID): a recreated PVC starts a new line. PVCs with less than a
// day of samples have no trend.
func Trends(samples []store.VolumeSample, now time.Time, window time.Duration) map[checks.VolumeKey]checks.VolumeTrend {
	type series struct {
		uid    string
		newest time.Time
		points []point
		uids   []string
	}
	byPVC := map[checks.VolumeKey]*series{}
	for _, s := range samples {
		if s.At.Before(now.Add(-window)) || s.At.After(now) || s.Stats.UsedBytes == nil {
			continue
		}
		k := checks.VolumeKey{Namespace: s.Namespace, PVC: s.PVC}
		se := byPVC[k]
		if se == nil {
			se = &series{}
			byPVC[k] = se
		}
		if s.At.After(se.newest) {
			se.newest, se.uid = s.At, s.UID
		}
		se.points = append(se.points, point{s.At, float64(*s.Stats.UsedBytes), s.Stats.AvailableBytes})
		se.uids = append(se.uids, s.UID)
	}
	out := map[checks.VolumeKey]checks.VolumeTrend{}
	for k, se := range byPVC {
		var pts []point
		for i, p := range se.points {
			// A sample without UID (the PVC was not known yet) belongs to
			// any.
			if se.uid == "" || se.uids[i] == "" || se.uids[i] == se.uid {
				pts = append(pts, p)
			}
		}
		t, ok := fit(pts, minSpan)
		if !ok {
			continue
		}
		var recentPts []point
		last := pts[0]
		for _, p := range pts {
			if p.at.After(last.at) {
				last = p
			}
		}
		for _, p := range pts {
			if last.at.Sub(p.at) <= recent {
				recentPts = append(recentPts, p)
			}
		}
		r, okRecent := fit(recentPts, recent/2)
		// The last day grew at least half as fast as the whole window.
		steady := t.r2 >= minR2 && okRecent && r.slope >= t.slope/2
		trend := checks.VolumeTrend{BytesPerDay: t.slope, Since: t.first}
		if steady && t.slope > 0 && last.available != nil {
			days := float64(*last.available) / t.slope
			// Beyond 100 years is "not in sight".
			if days < 36500 {
				trend.FullAt = last.at.Add(time.Duration(days * 24 * float64(time.Hour)))
			}
		}
		out[k] = trend
	}
	return out
}

type line struct {
	slope float64 // bytes per day
	r2    float64
	first time.Time
}

// fit is the least-squares line through the points; ok is false with
// fewer than minSamples points or a shorter span than span.
func fit(pts []point, span time.Duration) (line, bool) {
	if len(pts) < minSamples {
		return line{}, false
	}
	first, last := pts[0].at, pts[0].at
	for _, p := range pts {
		if p.at.Before(first) {
			first = p.at
		}
		if p.at.After(last) {
			last = p.at
		}
	}
	if last.Sub(first) < span {
		return line{}, false
	}
	var sx, sy, sxx, sxy float64
	n := float64(len(pts))
	for _, p := range pts {
		x := p.at.Sub(first).Hours() / 24
		sx += x
		sy += p.used
		sxx += x * x
		sxy += x * p.used
	}
	den := n*sxx - sx*sx
	if den == 0 {
		return line{}, false
	}
	slope := (n*sxy - sx*sy) / den
	intercept := (sy - slope*sx) / n
	mean := sy / n
	var ssTot, ssRes float64
	for _, p := range pts {
		x := p.at.Sub(first).Hours() / 24
		d := p.used - mean
		e := p.used - (intercept + slope*x)
		ssTot += d * d
		ssRes += e * e
	}
	r2 := 1.0
	if ssTot > 0 {
		r2 = 1 - ssRes/ssTot
	}
	return line{slope: slope, r2: r2, first: first}, true
}

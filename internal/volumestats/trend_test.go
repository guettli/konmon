package volumestats

import (
	"testing"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

func sample(pvc string, at time.Time, used, available uint64) store.VolumeSample {
	return store.VolumeSample{Namespace: "ns", PVC: pvc, At: at, Stats: checks.VolumeStats{UsedBytes: &used, AvailableBytes: &available}}
}

func TestTrends(t *testing.T) {
	now := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	var samples []store.VolumeSample
	for h := 72; h >= 0; h-- {
		at := now.Add(-time.Duration(h) * time.Hour)
		grown := uint64(72-h) * 1000 // 24000 bytes a day
		samples = append(samples,
			sample("growing", at, 100000+grown, 240000-grown),
			sample("flat", at, 5000, 5000),
		)
		if h <= 12 {
			samples = append(samples, sample("young", at, uint64(h), 10))
		}
	}
	got := Trends(samples, now, 72*time.Hour)
	g := got[checks.VolumeKey{Namespace: "ns", PVC: "growing"}]
	if g.BytesPerDay < 23999 || g.BytesPerDay > 24001 {
		t.Errorf("growth = %v", g.BytesPerDay)
	}
	// 168000 bytes left at 24000 a day: 7 days.
	if want := now.Add(7 * 24 * time.Hour); g.FullAt.Sub(want).Abs() > time.Minute {
		t.Errorf("full at %v, want %v", g.FullAt, want)
	}
	if f, ok := got[checks.VolumeKey{Namespace: "ns", PVC: "flat"}]; !ok || f.BytesPerDay != 0 || !f.FullAt.IsZero() {
		t.Errorf("flat = %+v, %v", f, ok)
	}
	if _, ok := got[checks.VolumeKey{Namespace: "ns", PVC: "young"}]; ok {
		t.Error("a trend from 12 hours")
	}
}

// series is a sample every hour for 72 hours; used gets the hours ago.
func series(pvc, uid string, now time.Time, used func(h uint64) uint64) []store.VolumeSample {
	var out []store.VolumeSample
	for h := uint64(72); h <= 72; h-- {
		s := sample(pvc, now.Add(-time.Duration(h)*time.Hour), used(h), 1000000)
		s.UID = uid
		out = append(out, s)
	}
	return out
}

// Growth which is not steady, or stopped, gets no full date.
func TestTrendsNotSteady(t *testing.T) {
	now := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	var samples []store.VolumeSample
	// A one-off copy of 100 KB 36 hours ago.
	samples = append(samples, series("copy", "", now, func(h uint64) uint64 {
		if h < 36 {
			return 200000
		}
		return 100000
	})...)
	// Grew steadily, stopped 20 hours ago (retention reached).
	samples = append(samples, series("plateau", "", now, func(h uint64) uint64 {
		return 100000 + 1000*(72-max(h, 20))
	})...)
	// Log rotation: grows 2 KB an hour, cut every 6 hours.
	samples = append(samples, series("sawtooth", "", now, func(h uint64) uint64 {
		return 100000 + 2000*(h%6)
	})...)
	got := Trends(samples, now, 72*time.Hour)
	for _, pvc := range []string{"copy", "plateau", "sawtooth"} {
		tr, ok := got[checks.VolumeKey{Namespace: "ns", PVC: pvc}]
		if !ok || !tr.FullAt.IsZero() {
			t.Errorf("%s: %+v %v, want a trend without full date", pvc, tr, ok)
		}
	}
}

// A PVC recreated under the same name: only the samples of the new one.
func TestTrendsRecreated(t *testing.T) {
	now := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	var samples []store.VolumeSample
	for _, s := range series("data", "old", now, func(uint64) uint64 { return 900000 }) {
		if s.At.Before(now.Add(-30 * time.Hour)) {
			samples = append(samples, s)
		}
	}
	for _, s := range series("data", "new", now, func(h uint64) uint64 { return 1000 * (72 - h) }) {
		if !s.At.Before(now.Add(-30 * time.Hour)) {
			samples = append(samples, s)
		}
	}
	tr := Trends(samples, now, 72*time.Hour)[checks.VolumeKey{Namespace: "ns", PVC: "data"}]
	if tr.BytesPerDay < 23999 || tr.BytesPerDay > 24001 || tr.FullAt.IsZero() {
		t.Errorf("trend = %+v, want 24000 a day of the new PVC", tr)
	}
}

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

package cmd

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

func TestVolumeStatsFromDB(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Hour)
	gi := uint64(1 << 30)
	for h := 48; h >= 0; h-- {
		at := now.Add(-time.Duration(h) * time.Hour)
		used := 50*gi + uint64(48-h)*gi/24 // 1 GiB a day
		stats := map[checks.VolumeKey]checks.VolumeStats{
			{Namespace: "db", PVC: "data"}: {Node: "n1", Time: at, UsedBytes: u(used), AvailableBytes: u(60*gi - used), CapacityBytes: u(60 * gi)},
		}
		if h > 5 {
			// Gone five hours ago: not current.
			stats[checks.VolumeKey{Namespace: "db", PVC: "old"}] = checks.VolumeStats{Node: "n1", Time: at, UsedBytes: u(1), AvailableBytes: u(1)}
		}
		if err := st.Update(ctx, func(tx *store.Tx) error { return tx.AddVolumeUsage(at, stats, nil) }); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.Close()

	stats, newest, err := volumeStatsFromDB(ctx, path, now)
	if err != nil {
		t.Fatal(err)
	}
	if !newest.Equal(now) || len(stats) != 1 {
		t.Fatalf("newest %v, stats %+v", newest, stats)
	}
	v := stats[checks.VolumeKey{Namespace: "db", PVC: "data"}]
	if v.Trend == nil || v.Trend.BytesPerDay < float64(gi)*0.99 || v.Trend.BytesPerDay > float64(gi)*1.01 {
		t.Fatalf("trend = %+v", v.Trend)
	}
	// 8 GiB left at 1 GiB a day.
	if want := now.Add(8 * 24 * time.Hour); v.Trend.FullAt.Sub(want).Abs() > time.Hour {
		t.Errorf("full at %v, want %v", v.Trend.FullAt, want)
	}

	r := buildVolumeReport(stats, nil, nil, nil)
	var out bytes.Buffer
	if err := printVolumeReport(&out, r); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(out.String()), " ")
	// The day of FullAt (checked above): near midnight it may be the day
	// before now+8d.
	want := "GROWTH/DAY FULL db data n1 60.0Gi 52.0Gi 8.0Gi 13% - +1.0Gi " + v.Trend.FullAt.UTC().Format(time.DateOnly)
	if !strings.Contains(text, want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
}

func TestSortBySoonestFull(t *testing.T) {
	at := func(d int) *time.Time { x := time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC); return &x }
	rows := []volumeRow{{PVC: "fullest"}, {PVC: "later", FullAt: at(9)}, {PVC: "flat"}, {PVC: "soon", FullAt: at(2)}}
	sortBySoonestFull(rows)
	got := make([]string, 0, len(rows))
	for _, r := range rows {
		got = append(got, r.PVC)
	}
	if strings.Join(got, " ") != "soon later fullest flat" {
		t.Errorf("order = %v", got)
	}
}

// konmon run stopped days ago: say so, not "no volume usage".
func TestVolumeStatsFromDBStale(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := st.Update(ctx, func(tx *store.Tx) error {
		return tx.AddVolumeUsage(old, map[checks.VolumeKey]checks.VolumeStats{{Namespace: "a", PVC: "b"}: {Time: old, UsedBytes: u(1)}}, nil)
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if _, _, err := volumeStatsFromDB(ctx, path, old.Add(10*24*time.Hour)); err == nil || !strings.Contains(err.Error(), "is konmon run running?") {
		t.Errorf("err = %v", err)
	}
}

func TestWithTrends(t *testing.T) {
	k := checks.VolumeKey{Namespace: "a", PVC: "b"}
	stats := map[checks.VolumeKey]checks.VolumeStats{k: {UsedBytes: u(1)}}
	h := &volumeHistory{trends: map[checks.VolumeKey]checks.VolumeTrend{k: {BytesPerDay: 5}}, computed: time.Now()}
	if got := h.withTrends(stats); got[k].Trend == nil || got[k].Trend.BytesPerDay != 5 || stats[k].Trend != nil {
		t.Errorf("with trends: %+v (the input must not change: %+v)", got, stats)
	}
	h.computed = time.Now().Add(-2 * time.Hour)
	if got := h.withTrends(stats); got[k].Trend != nil {
		t.Errorf("trends not recomputed for 2 hours are used: %+v", got)
	}
}

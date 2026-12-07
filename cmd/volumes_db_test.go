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
		if err := st.Update(ctx, func(tx *store.Tx) error { return tx.AddVolumeUsage(at, stats) }); err != nil {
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
	want := "GROWTH/DAY FULL db data n1 60.0Gi 52.0Gi 8.0Gi 13% - +1.0Gi " + now.Add(8*24*time.Hour).Format(time.DateOnly)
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

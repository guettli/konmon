package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/guettli/konmon/internal/checks"
)

func TestVolumeUsage(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	u := func(n uint64) *uint64 { return &n }
	key := checks.VolumeKey{Namespace: "db", PVC: "data"}
	at := time.Date(2026, 1, 1, 10, 5, 0, 0, time.UTC)
	for i, used := range []uint64{100, 110} {
		now := at.Add(time.Duration(i) * 20 * time.Minute)
		update(t, s, func(tx *Tx) error {
			return tx.AddVolumeUsage(now, map[checks.VolumeKey]checks.VolumeStats{
				key:                             {Node: "n1", Time: now, UsedBytes: u(used), AvailableBytes: u(900)},
				{Namespace: "db", PVC: "stale"}: {Node: "n1", UsedBytes: u(1), Stale: true},
			}, func(checks.VolumeKey) string { return "uid-1" })
		})
	}
	got, err := s.VolumeUsage(ctx, at.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// One row per hour: the last sample wins; stale stats are not stored.
	if len(got) != 1 || *got[0].Stats.UsedBytes != 110 || got[0].Stats.InodesFree != nil ||
		!got[0].Bucket.Equal(at.Truncate(time.Hour)) || !got[0].At.Equal(at.Add(20*time.Minute)) || got[0].Node != "n1" || got[0].UID != "uid-1" {
		t.Fatalf("samples = %+v", got)
	}
	if newest, err := s.NewestVolumeSample(ctx); err != nil || !newest.Equal(at.Add(20*time.Minute)) {
		t.Fatalf("samples = %+v", got)
	}
	update(t, s, func(tx *Tx) error {
		_, err := tx.Prune(at.Add(2 * time.Hour))
		return err
	})
	if got, _ := s.VolumeUsage(ctx, time.Time{}); len(got) != 0 {
		t.Errorf("after prune: %+v", got)
	}
	// A database of an older konmon has no table: no samples, no error.
	if _, err := s.db.ExecContext(ctx, "DROP TABLE volume_usage"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.VolumeUsage(ctx, time.Time{}); err != nil || got != nil {
		t.Errorf("without the table: %v, %v", got, err)
	}
	if newest, err := s.NewestVolumeSample(ctx); err != nil || !newest.IsZero() {
		t.Errorf("newest without the table: %v, %v", newest, err)
	}
}

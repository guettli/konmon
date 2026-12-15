package cmd

import (
	"context"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/volumestats"
)

// dbMaxAge: see volumestats.DBMaxAge.
const dbMaxAge = volumestats.DBMaxAge

// volumeStatsFromDB reads the newest stats of every volume from the
// database at path, see volumestats.StatsFromDB.
func volumeStatsFromDB(ctx context.Context, path string, now time.Time) (stats map[checks.VolumeKey]checks.VolumeStats, newest time.Time, err error) {
	st, err := store.OpenExisting(ctx, path)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = st.Close() }()
	return volumestats.StatsFromDB(ctx, st, now)
}

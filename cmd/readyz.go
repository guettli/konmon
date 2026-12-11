package cmd

import (
	"context"
	"log/slog"
	"time"

	"github.com/guettli/konmon/internal/apihealth"
	"github.com/guettli/konmon/internal/checks"
)

// readyzInterval: time between two reads of the API server's /readyz, for
// checks which use apiserver-readyz.
const readyzInterval = time.Minute

// collectReadyz reads /readyz every interval until ctx is done. It never
// returns an error: a failure is logged once, and again when it works
// again.
func collectReadyz(ctx context.Context, c *apihealth.Collector, interval time.Duration, log *slog.Logger) error {
	failing := false
	update := func() {
		err := c.Update(ctx, time.Now())
		switch {
		case ctx.Err() != nil:
		case err != nil && !failing:
			log.Warn("cannot read the readiness of the API server (/readyz); apiserver-not-ready does not check", "err", err)
			failing = true
		case err == nil && failing:
			log.Info("reading /readyz again")
			failing = false
		}
	}
	update()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			update()
		}
	}
}

// readyzFunc returns the readiness of c for the monitor; nil if c is nil.
func readyzFunc(c *apihealth.Collector) func(time.Time) *checks.APIServerReadyz {
	if c == nil {
		return nil
	}
	return c.Readyz
}

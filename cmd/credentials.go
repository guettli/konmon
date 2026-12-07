package cmd

import (
	"context"
	"log/slog"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/credentials"
)

// collectCredentials reads the Secrets every interval until ctx is done. It
// never returns an error: a failure is logged once, and again when it
// works again.
func collectCredentials(ctx context.Context, c *credentials.Collector, interval time.Duration, log *slog.Logger) error {
	failing := false
	update := func() {
		err := c.Update(ctx, time.Now())
		switch {
		case ctx.Err() != nil:
		case err != nil && !failing:
			log.Warn("cannot read Secrets (needs list on secrets); expiring certificates and tokens in Secrets are not checked", "err", err)
			failing = true
		case err == nil && failing:
			log.Info("reading Secrets again")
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

// skipNamespace drops the Secrets of namespaces konmon does not look into:
// not matched by -n (glob patterns; empty matches all), or excluded.
func skipNamespace(namespaces, exclude []string) func(string) bool {
	return func(ns string) bool {
		return len(namespaces) > 0 && !matchGlob(ns, namespaces) || matchGlob(ns, exclude)
	}
}

// credentialsFunc returns the credentials of c for the monitor; nil if c is
// nil.
func credentialsFunc(c *credentials.Collector) func(time.Time) (map[checks.SecretKey]checks.SecretCredentials, bool) {
	if c == nil {
		return nil
	}
	return c.Credentials
}

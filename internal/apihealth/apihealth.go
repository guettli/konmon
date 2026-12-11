// Package apihealth reads the readiness of the API servers
// (/readyz?verbose) for checks which use "apiserver-readyz".
package apihealth

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/rest"

	"github.com/guettli/konmon/internal/checks"
)

// Reads is how often Update asks: behind a load balancer each read may
// reach another API server.
const Reads = 3

// Parse returns the failing items of a /readyz?verbose body: lines like
// "[-]etcd failed: reason withheld".
func Parse(body []byte) []checks.ReadyzFailure {
	var failed []checks.ReadyzFailure
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		line, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "[-]")
		if !ok {
			continue
		}
		name, message, _ := strings.Cut(line, " ")
		message = strings.TrimSpace(strings.TrimPrefix(message, "failed"))
		message = strings.TrimSpace(strings.TrimPrefix(message, ":"))
		if name != "" {
			failed = append(failed, checks.ReadyzFailure{Name: name, Message: message})
		}
	}
	return failed
}

// Read asks /readyz?verbose once: the failing items, none if ready. An
// error if it was not answered (network, forbidden, another status).
func Read(ctx context.Context, c rest.Interface) ([]checks.ReadyzFailure, error) {
	var code int
	body, err := c.Get().AbsPath("/readyz").Param("verbose", "true").Do(ctx).StatusCode(&code).Raw()
	switch {
	case code == http.StatusOK && err == nil:
		return nil, nil
	case code == http.StatusInternalServerError:
		// Not ready: the body says why.
		if failed := Parse(body); len(failed) > 0 {
			return failed, nil
		}
	}
	if err == nil {
		err = fmt.Errorf("status %d", code)
	}
	return nil, fmt.Errorf("read /readyz: %w", err)
}

// Collector keeps the latest readiness of the API servers.
type Collector struct {
	Client rest.Interface
	// MaxAge: older readiness counts as not known.
	MaxAge time.Duration

	mu     sync.Mutex
	latest *checks.APIServerReadyz
}

// Update reads /readyz Reads times. If no read was answered, it returns
// the error and the previous readiness stays (until MaxAge).
func (c *Collector) Update(ctx context.Context, now time.Time) error {
	r, err := ReadAll(ctx, c.Client, now)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.latest = r
	c.mu.Unlock()
	return nil
}

// Readyz returns the latest readiness; nil if none, or older than MaxAge.
func (c *Collector) Readyz(now time.Time) *checks.APIServerReadyz {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.latest == nil || c.MaxAge > 0 && now.Sub(c.latest.Time) > c.MaxAge {
		return nil
	}
	return c.latest
}

// ReadAll reads /readyz Reads times and merges the answers; an error if
// none was answered.
func ReadAll(ctx context.Context, c rest.Interface, now time.Time) (*checks.APIServerReadyz, error) {
	r := &checks.APIServerReadyz{Time: now}
	byName := map[string]checks.ReadyzFailure{}
	var errs []error
	for range Reads {
		failed, err := Read(ctx, c)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		r.Reads++
		if len(failed) > 0 {
			r.FailedReads++
		}
		for _, f := range failed {
			if _, ok := byName[f.Name]; !ok {
				byName[f.Name] = f
			}
		}
	}
	if r.Reads == 0 {
		return nil, errors.Join(errs...)
	}
	for _, f := range byName {
		r.Failed = append(r.Failed, f)
	}
	slices.SortFunc(r.Failed, func(a, b checks.ReadyzFailure) int { return strings.Compare(a.Name, b.Name) })
	return r, nil
}

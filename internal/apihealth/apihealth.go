// Package apihealth reads the readiness of the API server (/readyz?verbose)
// for checks which use "apiserver-readyz".
package apihealth

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/rest"

	"github.com/guettli/konmon/internal/checks"
)

// Timeout of one read.
const Timeout = 10 * time.Second

// Parse returns the failing items of a /readyz?verbose body (lines like
// "[-]etcd failed: reason withheld"), and whether it is the body of an API
// server's health check at all ("[+]..." or "[-]..." lines).
func Parse(body []byte) (failed []checks.ReadyzFailure, healthz bool) {
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[+]") {
			healthz = true
			continue
		}
		line, ok := strings.CutPrefix(line, "[-]")
		if !ok {
			continue
		}
		healthz = true
		name, message, _ := strings.Cut(line, " ")
		message = strings.TrimSpace(strings.TrimPrefix(message, "failed"))
		message = strings.TrimSpace(strings.TrimPrefix(message, ":"))
		if name != "" {
			failed = append(failed, checks.ReadyzFailure{Name: name, Message: message})
		}
	}
	return failed, healthz
}

// ErrNotServed: the server of the kubeconfig answers 404 for /readyz.
// Every API server serves it (also to anonymous users), so the kubeconfig
// points to something in front of it, e.g. the proxy of Rancher
// (https://rancher/k8s/clusters/ID), which passes only API paths on.
var ErrNotServed = errors.New("the server of the kubeconfig does not serve /readyz (404): " +
	"probably a proxy in front of the API server, like Rancher's /k8s/clusters/...; " +
	"with a kubeconfig for the API server itself it works")

// Read asks /readyz?verbose of the API server konmon is connected to: its
// failing items, none if it is ready. An error if it was not answered
// (network, forbidden, another status), or not by an API server (e.g. a
// login page of a proxy).
func Read(ctx context.Context, c rest.Interface, now time.Time) (*checks.APIServerReadyz, error) {
	var code int
	body, err := c.Get().AbsPath("/readyz").Param("verbose", "true").Timeout(Timeout).Do(ctx).StatusCode(&code).Raw()
	failed, healthz := Parse(body)
	switch {
	case code == http.StatusOK && err == nil && healthz && len(failed) == 0:
		return &checks.APIServerReadyz{Time: now}, nil
	case code == http.StatusInternalServerError && len(failed) > 0:
		// Not ready: the body says why.
		return &checks.APIServerReadyz{Time: now, Failed: failed}, nil
	case code == http.StatusNotFound:
		return nil, ErrNotServed
	case err == nil:
		err = fmt.Errorf("status %d, not the answer of an API server", code)
	}
	return nil, fmt.Errorf("read /readyz: %w", err)
}

// Collector keeps the latest readiness of the API server.
type Collector struct {
	Client rest.Interface
	// MaxAge: older readiness counts as not known.
	MaxAge time.Duration

	mu     sync.Mutex
	latest *checks.APIServerReadyz
	err    error
}

// Update reads /readyz. If that fails, it returns the error and the
// previous readiness stays (until MaxAge).
func (c *Collector) Update(ctx context.Context, now time.Time) error {
	r, err := Read(ctx, c.Client, now)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
	if err != nil {
		return err
	}
	c.latest = r
	return nil
}

// Err returns the error of the last read; nil if it worked or there was
// none yet.
func (c *Collector) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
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

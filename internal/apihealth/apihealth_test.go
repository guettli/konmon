package apihealth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"

	"github.com/guettli/konmon/internal/checks"
)

// notReady is how k8s.io/apiserver answers /readyz?verbose&exclude=log
// while etcd is down.
const notReady = `[+]ping ok
[+]log excluded: ok
[-]etcd failed: reason withheld
[-]etcd-readiness failed: reason withheld
[+]informer-sync ok
[+]poststarthook/start-apiextensions-controllers ok
[+]shutdown ok
readyz check failed
`

const ready = "[+]ping ok\n[+]etcd ok\n[+]shutdown ok\nreadyz check passed\n"

func TestParse(t *testing.T) {
	got, healthz := Parse([]byte(notReady))
	want := []checks.ReadyzFailure{{Name: "etcd", Message: "reason withheld"}, {Name: "etcd-readiness", Message: "reason withheld"}}
	if !healthz || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, healthz)
	}
	if got, healthz := Parse([]byte(ready)); !healthz || len(got) != 0 {
		t.Errorf("ready: %+v, %v", got, healthz)
	}
	if _, healthz := Parse([]byte("<html><body>Sign in</body></html>")); healthz {
		t.Error("a login page is not a health check")
	}
}

// server answers every request with the status and body.
func server(t *testing.T, status int, body string, delay time.Duration) rest.Interface {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" || r.URL.Query().Get("verbose") != "true" {
			http.NotFound(w, r)
			return
		}
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return discovery.NewDiscoveryClientForConfigOrDie(&rest.Config{Host: srv.URL}).RESTClient()
}

func TestRead(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()

	r, err := Read(ctx, server(t, http.StatusOK, ready, 0), now)
	if err != nil || len(r.Failed) != 0 || !r.Time.Equal(now) {
		t.Errorf("ready: %+v, %v", r, err)
	}
	r, err = Read(ctx, server(t, http.StatusInternalServerError, notReady, 0), now)
	if err != nil || len(r.Failed) != 2 || r.Failed[0].Name != "etcd" {
		t.Errorf("not ready: %+v, %v", r, err)
	}
	for name, c := range map[string]rest.Interface{
		"forbidden":         server(t, http.StatusForbidden, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403}`, 0),
		"503":               server(t, http.StatusServiceUnavailable, "no healthy upstream", 0),
		"500 without items": server(t, http.StatusInternalServerError, "proxy error", 0),
		"200 login page":    server(t, http.StatusOK, "<html><body>Sign in</body></html>", 0),
	} {
		if r, err := Read(ctx, c, now); err == nil || errors.Is(err, ErrNotServed) {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
	// A proxy which passes only API paths on (Rancher).
	notFound := server(t, http.StatusNotFound,
		`{"kind":"Status","apiVersion":"v1","status":"Failure","message":"the server could not find the requested resource","reason":"NotFound","code":404}`, 0)
	if _, err := Read(ctx, notFound, now); !errors.Is(err, ErrNotServed) {
		t.Errorf("404: %v", err)
	}
}

func TestReadTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Read(ctx, server(t, http.StatusOK, ready, time.Minute), start); err == nil {
		t.Error("hanging: no error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestCollector(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := &Collector{Client: server(t, http.StatusInternalServerError, notReady, 0), MaxAge: 4 * time.Minute}
	if c.Readyz(now) != nil || c.Err() != nil {
		t.Fatal("known before the first read")
	}
	if err := c.Update(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if r := c.Readyz(now.Add(4 * time.Minute)); r == nil || len(r.Failed) != 2 {
		t.Errorf("latest: %+v", r)
	}
	// A failed read keeps the previous readiness until MaxAge, and Err says
	// why.
	c.Client = server(t, http.StatusForbidden, "forbidden", 0)
	if err := c.Update(context.Background(), now.Add(time.Minute)); err == nil {
		t.Error("forbidden: no error")
	}
	if err := c.Err(); err == nil || !strings.Contains(err.Error(), "read /readyz") {
		t.Errorf("Err: %v", err)
	}
	if c.Readyz(now.Add(2*time.Minute)) == nil || c.Readyz(now.Add(5*time.Minute)) != nil {
		t.Error("MaxAge")
	}
}

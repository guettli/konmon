package apihealth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"

	"github.com/guettli/konmon/internal/checks"
)

const notReady = `[+]ping ok
[+]log ok
[-]etcd failed: reason withheld
[+]informer-sync ok
[-]poststarthook/start-apiextensions-controllers failed: not finished
[-]shutdown failed
readyz check failed
`

func TestParse(t *testing.T) {
	got := Parse([]byte(notReady))
	want := []checks.ReadyzFailure{
		{Name: "etcd", Message: "reason withheld"},
		{Name: "poststarthook/start-apiextensions-controllers", Message: "not finished"},
		{Name: "shutdown", Message: ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	if got := Parse([]byte("[+]ping ok\n[+]etcd excluded: ok\nreadyz check passed\n")); len(got) != 0 {
		t.Errorf("ready: %+v", got)
	}
}

// server answers /readyz with the given statuses and bodies in turn.
func server(t *testing.T, answers ...func(w http.ResponseWriter)) rest.Interface {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" || r.URL.Query().Get("verbose") != "true" {
			http.NotFound(w, r)
			return
		}
		answers[int(n.Add(1)-1)%len(answers)](w)
	}))
	t.Cleanup(srv.Close)
	return discovery.NewDiscoveryClientForConfigOrDie(&rest.Config{Host: srv.URL}).RESTClient()
}

func ready(w http.ResponseWriter) { _, _ = w.Write([]byte("[+]ping ok\nreadyz check passed\n")) }

func failing(w http.ResponseWriter) {
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write([]byte(notReady))
}

func forbidden(w http.ResponseWriter) {
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403}`))
}

func TestReadAll(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()

	r, err := ReadAll(ctx, server(t, ready), now)
	if err != nil || r.Reads != Reads || r.FailedReads != 0 || len(r.Failed) != 0 || !r.Time.Equal(now) {
		t.Errorf("ready: %+v, %v", r, err)
	}

	// One of three API servers is not ready; a read which fails does not
	// count.
	r, err = ReadAll(ctx, server(t, ready, failing, forbidden), now)
	if err != nil || r.Reads != 2 || r.FailedReads != 1 || len(r.Failed) != 3 || r.Failed[0].Name != "etcd" {
		t.Errorf("one failing: %+v, %v", r, err)
	}

	if r, err = ReadAll(ctx, server(t, forbidden), now); err == nil {
		t.Errorf("forbidden: %+v", r)
	}
}

func TestCollectorMaxAge(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := &Collector{Client: server(t, failing), MaxAge: 4 * time.Minute}
	if c.Readyz(now) != nil {
		t.Fatal("known before the first read")
	}
	if err := c.Update(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if r := c.Readyz(now.Add(4 * time.Minute)); r == nil || r.FailedReads != Reads {
		t.Errorf("latest: %+v", r)
	}
	// A failed update keeps the previous readiness until MaxAge.
	c.Client = server(t, forbidden)
	if err := c.Update(context.Background(), now.Add(time.Minute)); err == nil {
		t.Error("forbidden: no error")
	}
	if c.Readyz(now.Add(2*time.Minute)) == nil || c.Readyz(now.Add(5*time.Minute)) != nil {
		t.Error("MaxAge")
	}
}

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/config"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/usage"
)

var t0 = time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)

var deployGVR = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}

func testServer(t *testing.T) *Server {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	ref := store.ObjectRef{GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web"}
	obj := func(rv string, replicas int) []byte {
		return []byte(`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"shop","uid":"uid-web","creationTimestamp":"2026-10-01T00:00:00Z","resourceVersion":"` +
			rv + `"},"spec":{"replicas":` + strconv.Itoa(replicas) + `}}`)
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		if _, err := tx.UpsertObject(ref, "1", "h1", obj("1", 1), true, t0); err != nil {
			return err
		}
		if _, err := tx.UpsertObject(ref, "2", "h2", obj("2", 3), true, t0.Add(time.Minute)); err != nil {
			return err
		}
		other := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "pods"}, Kind: "Pod", Namespace: "kube-system", Name: "dns", UID: "uid-dns"}
		if _, err := tx.UpsertObject(other, "5", "h5", []byte(`{"kind":"Pod"}`), false, t0); err != nil {
			return err
		}
		if _, err := tx.UpdateConditions("uid-web", []store.Condition{{Type: "Available", Status: "False", Reason: "MinimumReplicasUnavailable"}}, t0); err != nil {
			return err
		}
		_, _, err := tx.SyncFindings([]checks.Finding{
			{Check: "conditions", Severity: "warning", GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web", Message: "Available=False"},
			{Check: "container-cpu-limit", Severity: "info", GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web", Key: "c", Message: "limit"},
			{Check: "old", Severity: "critical", GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web", Message: "gone"},
		}, nil, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		_, _, err := tx.SyncFindings([]checks.Finding{
			{Check: "conditions", Severity: "warning", GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web", Message: "Available=False"},
			{Check: "container-cpu-limit", Severity: "info", GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web", Key: "c", Message: "limit"},
		}, nil, t0.Add(2*time.Minute))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	ro, err := store.OpenExisting(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close() })
	cfg, err := config.Parse([]byte("ignore:\n- check: container-cpu-limit\n  comment: fine\n"), "ignore.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Store: ro, Config: cfg, DB: "konmon.db", Now: func() time.Time { return t0.Add(time.Hour) }}
}

func get(t *testing.T, h http.Handler, path string, v any) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8090"+path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if v != nil {
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	return rec
}

func TestFindings(t *testing.T) {
	h := testServer(t).Handler()
	var open struct{ Findings []Finding }
	get(t, h, "/api/findings", &open)
	if len(open.Findings) != 2 || open.Findings[0].Level != "WARN" || open.Findings[1].Level != "INFO" {
		t.Fatalf("open: %+v", open.Findings)
	}
	if !strings.HasPrefix(open.Findings[1].Ignored, "ignore.yaml") || !strings.HasSuffix(open.Findings[1].Ignored, ": fine") || open.Findings[0].Ignored != "" {
		t.Errorf("ignored: %+v", open.Findings)
	}
	var all struct{ Findings []Finding }
	get(t, h, "/api/findings?since=24h", &all)
	if len(all.Findings) != 3 || all.Findings[0].Check != "old" || all.Findings[0].Resolved.IsZero() {
		t.Errorf("since: %+v", all.Findings)
	}
	var then struct {
		At       time.Time
		Findings []Finding
	}
	get(t, h, "/api/findings?at=2026-10-24T12:01:00Z", &then)
	if len(then.Findings) != 3 || !then.At.Equal(t0.Add(time.Minute)) {
		t.Errorf("at: %+v", then)
	}
	get(t, h, "/api/findings?at=30m", &then)
	if len(then.Findings) != 2 {
		t.Errorf("at, a duration ago: %+v", then)
	}
	for _, bad := range []string{"noon", "-1h", "2030-01-01T00:00:00Z"} {
		if rec := get(t, h, "/api/findings?at="+bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("bad at %s: %d", bad, rec.Code)
		}
	}
	var both struct {
		At     time.Time
		Oldest time.Time
	}
	get(t, h, "/api/findings?at=2026-10-24T12:01:00.5%2B02:00&since=24h", &both)
	if !both.At.Equal(time.Date(2026, 10, 24, 10, 1, 0, 5e8, time.UTC)) || !both.Oldest.Equal(t0) {
		t.Errorf("at with offset takes precedence over since: %+v", both)
	}
	var some struct{ Findings []Finding }
	get(t, h, "/api/findings?since=24h&uids=uid-web,uid-x", &some)
	if len(some.Findings) != 3 {
		t.Errorf("uids: %+v", some.Findings)
	}
	get(t, h, "/api/findings?uids=uid-x", &some)
	if len(some.Findings) != 0 {
		t.Errorf("uids, none: %+v", some.Findings)
	}
	if rec := get(t, h, "/api/findings?since=yesterday", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad since: %d", rec.Code)
	}
	var sum summary
	get(t, h, "/api/summary", &sum)
	if sum.Levels["WARN"] != 1 || sum.Levels["INFO"] != 0 || sum.Objects != 2 || sum.Types != 2 {
		t.Errorf("summary: %+v", sum)
	}
}

func TestObjects(t *testing.T) {
	h := testServer(t).Handler()
	var list struct {
		Objects []Object
		Total   int
	}
	get(t, h, "/api/objects?resource=deployments.apps", &list)
	if list.Total != 1 || list.Objects[0].UID != "uid-web" || list.Objects[0].Resource != "deployments.apps" {
		t.Errorf("by resource: %+v", list)
	}
	get(t, h, "/api/objects?q=DNS", &list)
	if list.Total != 1 || list.Objects[0].Name != "dns" {
		t.Errorf("search: %+v", list)
	}
	get(t, h, "/api/objects?q=kube-system+dns", &list)
	if list.Total != 1 {
		t.Errorf("search words: %+v", list)
	}
	get(t, h, "/api/objects?q=kube-system+web", &list)
	if list.Total != 0 {
		t.Errorf("search words, no match: %+v", list)
	}
	get(t, h, "/api/objects?sort=name&dir=desc", &list)
	if len(list.Objects) != 2 || list.Objects[0].Name != "web" {
		t.Errorf("sort: %+v", list)
	}
	get(t, h, "/api/objects?namespace=shop&resource=pods", &list)
	if list.Total != 0 {
		t.Errorf("no match: %+v", list)
	}
	var types []Resource
	get(t, h, "/api/resources", &types)
	if len(types) != 2 || types[0].Resource != "pods" || types[1].Resource != "deployments.apps" {
		t.Errorf("resources: %+v", types)
	}

	var d objectDetail
	get(t, h, "/api/objects/uid-web", &d)
	if d.Kind != "Deployment" || !d.CreatedAt.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) || !strings.Contains(d.YAML, "replicas: 3") || len(d.Findings) != 3 ||
		len(d.Conditions) != 1 || len(d.Revisions) != 2 || d.RevisionCount != 2 || d.Revisions[0].ResourceVersion != "2" {
		t.Errorf("object: %+v", d)
	}
	var pod objectDetail
	get(t, h, "/api/objects/uid-dns", &pod)
	if !pod.CreatedAt.IsZero() {
		t.Errorf("without creationTimestamp: %+v", pod)
	}
	if rec := get(t, h, "/api/objects/nope", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing object: %d", rec.Code)
	}

	var rev revisionDetail
	get(t, h, "/api/objects/uid-web/revisions/2", &rev)
	if rev.Previous != "1" || !strings.Contains(rev.Diff, "-  replicas: 1\n+  replicas: 3") || strings.Contains(rev.Diff, "resourceVersion:") {
		t.Errorf("revision diff:\n%s", rev.Diff)
	}
	var first revisionDetail
	get(t, h, "/api/objects/uid-web/revisions/1", &first)
	if first.Previous != "" || first.Diff != "" || !strings.Contains(first.YAML, "replicas: 1") {
		t.Errorf("first revision: %+v", first)
	}
	if rec := get(t, h, "/api/objects/uid-web/revisions/9", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing revision: %d", rec.Code)
	}
}

func TestGuard(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	for _, tc := range []struct {
		method, host string
		want         int
	}{
		{http.MethodGet, "localhost:8090", http.StatusOK},
		{http.MethodGet, "127.0.0.1:8090", http.StatusOK},
		{http.MethodGet, "[::1]:8090", http.StatusOK},
		{http.MethodGet, "evil.example:8090", http.StatusForbidden},
		{http.MethodPost, "localhost:8090", http.StatusMethodNotAllowed},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, "http://x/api/summary", nil)
		req.Host = tc.host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.host, rec.Code, tc.want)
		}
	}
	s.AllowAnyHost = true
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://evil.example/api/summary", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("AllowAnyHost: %d", rec.Code)
	}
	rec = get(t, h, "/", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "main.js") {
		t.Errorf("index: %d", rec.Code)
	}
	if !IsLoopbackAddr(&net.TCPAddr{IP: net.IPv6loopback}) || IsLoopbackAddr(&net.TCPAddr{IP: net.IPv4zero}) {
		t.Error("IsLoopbackAddr")
	}
}

func TestChanges(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	type resp struct {
		Changes []Change
		Next    string
	}
	var all resp
	get(t, h, "/api/changes?since=24h&first=1&status=1", &all)
	if len(all.Changes) != 2 || all.Changes[0].ResourceVersion != "2" || !all.Changes[1].First ||
		!slices.Equal(all.Changes[0].Paths, []string{"spec.replicas"}) || all.Changes[0].StatusOnly || all.Next != "" {
		t.Fatalf("changes: %+v", all)
	}
	var changes resp
	get(t, h, "/api/changes?since=24h", &changes)
	if len(changes.Changes) != 1 || changes.Changes[0].First {
		t.Errorf("without first revisions: %+v", changes)
	}
	var page resp
	get(t, h, "/api/changes?since=24h&first=1&limit=1", &page)
	if len(page.Changes) != 1 || page.Next == "" {
		t.Fatalf("page 1: %+v", page)
	}
	get(t, h, "/api/changes?since=24h&first=1&limit=1&before="+page.Next, &page)
	if len(page.Changes) != 1 || !page.Changes[0].First {
		t.Errorf("page 2: %+v", page)
	}
	get(t, h, "/api/changes?first=1&from=2026-10-24T12:00:30Z&until=2026-10-24T12:02:00Z", &page)
	if len(page.Changes) != 1 || page.Changes[0].ResourceVersion != "2" {
		t.Errorf("from/until: %+v", page)
	}
	get(t, h, "/api/changes?since=24h&first=1&namespace=other", &page)
	if len(page.Changes) != 0 {
		t.Errorf("namespace: %+v", page)
	}
	for _, bad := range []string{"since=x", "from=yesterday", "before=1"} {
		if rec := get(t, h, "/api/changes?"+bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
}

func TestChangedPaths(t *testing.T) {
	a := `{"metadata":{"resourceVersion":"1","labels":{"a":"1"}},"spec":{"x":1,"list":[1]},"status":{"t":"1"}}`
	b := `{"metadata":{"resourceVersion":"2","labels":{"a":"2"}},"spec":{"x":1,"list":[2]},"status":{"t":"2","new":true}}`
	paths, statusOnly := changedPaths([]byte(a), []byte(b))
	if !slices.Equal(paths, []string{"metadata.labels.a", "spec.list", "status.new", "status.t"}) || statusOnly {
		t.Errorf("got %v %v", paths, statusOnly)
	}
	c := `{"metadata":{"resourceVersion":"3","labels":{"a":"2"}},"spec":{"x":1,"list":[2]},"status":{"t":"3"}}`
	paths, statusOnly = changedPaths([]byte(b), []byte(c))
	if !slices.Equal(paths, []string{"status.new", "status.t"}) || !statusOnly {
		t.Errorf("status only: got %v %v", paths, statusOnly)
	}
	if paths, noise := changedPaths([]byte(c), []byte(c)); len(paths) != 0 || !noise {
		t.Errorf("only noisy metadata is noise: %v %v", paths, noise)
	}
}

func TestUsage(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	ref := store.ObjectRef{GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web"}
	web := `{"spec":{"replicas":3,"template":{"spec":{"containers":[{"name":"app","resources":{"requests":{"cpu":"500m","memory":"1Gi"},"limits":{"memory":"2Gi"}}}]}}}}`
	err = st.Update(ctx, func(tx *store.Tx) error {
		if _, err := tx.UpsertObject(ref, "1", "h1", []byte(web), false, t0); err != nil {
			return err
		}
		rollout := store.ObjectRef{GVR: usage.WorkloadResources["Rollout"], Kind: "Rollout", Namespace: "shop", Name: "ro", UID: "uid-ro"}
		if _, err := tx.UpsertObject(rollout, "1", "h", []byte(`{"spec":{"replicas":2,"workloadRef":{"kind":"Deployment","name":"web"}}}`), false, t0); err != nil {
			return err
		}
		small := store.ObjectRef{GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "small", UID: "uid-small"}
		if _, err := tx.UpsertObject(small, "1", "h", []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"app","resources":{"limits":{"memory":"50Mi"}}}]}}}}`), false, t0); err != nil {
			return err
		}
		for h := range 30 {
			samples := []usage.Sample{
				{Key: usage.Key{Namespace: "shop", Kind: "Deployment", Workload: "web", Container: "app"}, CPU: 0.1, Memory: 100 << 20},
				{Key: usage.Key{Namespace: "shop", Kind: "Pod", Workload: "debug", Container: "sh"}, CPU: 0.01, Memory: 10 << 20},
				{Key: usage.Key{Namespace: "shop", Kind: "Rollout", Workload: "ro", Container: "app"}, CPU: 0.2, Memory: 10 << 20},
				{Key: usage.Key{Namespace: "shop", Kind: "Deployment", Workload: "small", Container: "app"}, CPU: 0.01, Memory: 100 << 20},
			}
			if h < 2 {
				samples = append(samples, usage.Sample{Key: usage.Key{Namespace: "shop", Kind: "Deployment", Workload: "new", Container: "app"}, CPU: 0.1, Memory: 1 << 20})
			}
			if err := tx.AddUsage(t0.Add(time.Duration(h)*time.Hour), samples); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, Now: func() time.Time { return t0.Add(30 * time.Hour) }}
	t.Cleanup(func() { _ = st.Close() })
	var resp struct{ Containers []ContainerUsage }
	get(t, s.Handler(), "/api/usage", &resp)
	if len(resp.Containers) != 5 {
		t.Fatalf("got %+v", resp.Containers)
	}
	byName := map[string]ContainerUsage{}
	for _, c := range resp.Containers {
		byName[c.Workload] = c
	}
	w := byName["web"]
	if w.UID != "uid-web" || w.Replicas != 3 || w.CPURequest != "500m" || w.SuggestCPU != "100m" || w.SuggestMemory != "115Mi" ||
		w.CPURequestCores != 0.5 || w.AboveLimit ||
		w.Command != "kubectl -n shop set resources deployments/web -c app --requests=cpu=100m,memory=115Mi" {
		t.Errorf("web: %+v", w)
	}
	if d := byName["debug"]; d.Command != "" || d.SuggestCPU != "10m" || d.UID != "" {
		t.Errorf("a bare Pod gets no command: %+v", d)
	}
	if n := byName["new"]; n.Enough || n.SuggestCPU != "" || n.Command != "" {
		t.Errorf("too little data: %+v", n)
	}
	if ro := byName["ro"]; ro.Template != "Deployment/web" || ro.CPURequest != "500m" || ro.Replicas != 2 || ro.Command != "" || ro.SuggestCPU != "200m" {
		t.Errorf("Rollout with workloadRef: %+v", ro)
	}
	if sm := byName["small"]; !sm.AboveLimit || sm.Command != "" || !sm.RequestFromLimit || sm.MemoryRequestBytes != 50<<20 {
		t.Errorf("above the limit, request from the limit: %+v", sm)
	}
	var shopOnly struct{ Containers []ContainerUsage }
	get(t, s.Handler(), "/api/usage?namespace=other", &shopOnly)
	if len(shopOnly.Containers) != 0 {
		t.Errorf("namespace filter: %+v", shopOnly.Containers)
	}
	var series []UsagePoint
	get(t, s.Handler(), "/api/usage/series?namespace=shop&kind=Deployment&workload=web&container=app", &series)
	if len(series) != 30 || series[0].CPUAvg != 0.1 || series[0].MemMax != 100<<20 || !series[0].Start.Before(series[1].Start) {
		t.Errorf("series: %d %+v", len(series), series[:min(len(series), 2)])
	}
	if rec := get(t, s.Handler(), "/api/usage/series?namespace=shop", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("series without container: %d", rec.Code)
	}
	if rec := get(t, s.Handler(), "/api/usage?since=0s", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("since=0: %d", rec.Code)
	}
}

// TestChangesPaging: pages fill in the middle of batches, filters drop
// rows, and no row is lost or repeated.
func TestChangesPaging(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ref := store.ObjectRef{GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web"}
	// 1 first revision, then 30 changes: every third one of spec, the
	// others of status only.
	err = st.Update(ctx, func(tx *store.Tx) error {
		for i := range 31 {
			// spec.n changes every third time, status.n every time.
			obj := `{"metadata":{"name":"web"},"spec":{"n":` + strconv.Itoa(i/3*3) + `},"status":{"n":` + strconv.Itoa(i) + `}}`
			if _, err := tx.UpsertObject(ref, strconv.Itoa(i), "h"+strconv.Itoa(i), []byte(obj), true, t0.Add(time.Duration(i)*time.Minute)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Now: func() time.Time { return t0.Add(time.Hour) }}).Handler()
	collect := func(query string, limit int) []string {
		var rvs []string
		next := ""
		for range 100 {
			var page changePage
			u := "/api/changes?since=24h&limit=" + strconv.Itoa(limit) + query
			if next != "" {
				u += "&before=" + next
			}
			get(t, h, u, &page)
			for _, c := range page.Changes {
				rvs = append(rvs, c.ResourceVersion)
			}
			if page.Next == "" {
				return rvs
			}
			next = page.Next
		}
		t.Fatal("no end")
		return nil
	}
	all := collect("&status=1&first=1", 1000)
	if len(all) != 31 || all[0] != "30" || all[30] != "0" {
		t.Fatalf("all: %v", all)
	}
	for _, limit := range []int{1, 2, 3, 7} {
		if got := collect("&status=1&first=1", limit); !slices.Equal(got, all) {
			t.Errorf("limit %d: %v", limit, got)
		}
	}
	spec := collect("", 1000)
	if !slices.Equal(spec, []string{"30", "27", "24", "21", "18", "15", "12", "9", "6", "3"}) {
		t.Errorf("spec changes: %v", spec)
	}
	for _, limit := range []int{1, 4} {
		if got := collect("", limit); !slices.Equal(got, spec) {
			t.Errorf("spec, limit %d: %v", limit, got)
		}
	}

	// After pruning, the oldest kept revision is a change whose previous
	// revision is gone, not the first one.
	err = st.Update(ctx, func(tx *store.Tx) error {
		_, err := tx.Prune(t0.Add(9*time.Minute + 30*time.Second))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var page changePage
	get(t, h, "/api/changes?since=24h&limit=1000&status=1&first=1", &page)
	last := page.Changes[len(page.Changes)-1]
	if len(page.Changes) != 21 || last.ResourceVersion != "10" || last.First || !last.PreviousPruned {
		t.Errorf("after pruning: %d changes, last %+v", len(page.Changes), last)
	}
}

func TestVolumes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pvcGVR := schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}
	pvGVR := schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumes"}
	u := func(v uint64) *uint64 { return &v }
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, name := range []string{"data", "idle"} {
			ref := store.ObjectRef{GVR: pvcGVR, Kind: "PersistentVolumeClaim", Namespace: "shop", Name: name, UID: "uid-" + name}
			obj := `{"spec":{"storageClassName":"fast","resources":{"requests":{"storage":"10Gi"}}}}`
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(obj), false, t0); err != nil {
				return err
			}
		}
		pv := store.ObjectRef{GVR: pvGVR, Kind: "PersistentVolume", Name: "pv-data", UID: "uid-pv"}
		pvObj := `{"metadata":{"annotations":{"pv.kubernetes.io/provisioned-by":"rancher.io/local-path"}},"spec":{"hostPath":{"path":"/x"},"claimRef":{"namespace":"shop","name":"data"}}}`
		if _, err := tx.UpsertObject(pv, "1", "h", []byte(pvObj), false, t0); err != nil {
			return err
		}
		for h := range 48 {
			at := t0.Add(time.Duration(h) * time.Hour)
			used := uint64(1<<30) + uint64(h)*(100<<20)
			stats := map[checks.VolumeKey]checks.VolumeStats{
				{Namespace: "shop", PVC: "data"}: {
					Node: "n1", Pod: "db-0", Time: at, UsedBytes: u(used), AvailableBytes: u(10<<30 - used), CapacityBytes: u(10 << 30),
					Inodes: u(1000), InodesUsed: u(uint64(10 + h)),
				},
			}
			if err := tx.AddVolumeUsage(at, stats, func(checks.VolumeKey) string { return "uid-data" }); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, Now: func() time.Time { return t0.Add(47*time.Hour + 30*time.Minute) }}
	var resp struct {
		Note    string
		Volumes []Volume
	}
	get(t, s.Handler(), "/api/volumes", &resp)
	if resp.Note != "" || len(resp.Volumes) != 2 {
		t.Fatalf("got %+v", resp)
	}
	d, idle := resp.Volumes[0], resp.Volumes[1]
	if d.PVC != "data" || !d.Mounted || !d.NodeFilesystem || d.StorageClass != "fast" || d.Requested != "10Gi" ||
		d.FreePercent == nil || d.GrowthBytesPerDay == nil || *d.GrowthBytesPerDay < 2000<<20 || d.FullAt == nil {
		t.Errorf("data: %+v", d)
	}
	if idle.PVC != "idle" || idle.Mounted || idle.FreePercent != nil || idle.UID != "uid-idle" {
		t.Errorf("idle: %+v", idle)
	}
	var points []VolumePoint
	get(t, s.Handler(), "/api/volumes/series?namespace=shop&pvc=data", &points)
	// The samples of the last 3 days (the test's now is t0+47.5h).
	if len(points) != 48 || points[0].UID != "uid-data" || !points[0].At.Before(points[1].At) || *points[47].UsedBytes != uint64(1<<30)+47*(100<<20) {
		t.Errorf("series: %d", len(points))
	}
	if len(points) == 48 && (points[47].Inodes == nil || *points[47].Inodes != 1000 || points[47].InodesUsed == nil || *points[47].InodesUsed != 57) {
		t.Errorf("inodes: %+v", points[47])
	}
	if rec := get(t, s.Handler(), "/api/volumes/series?namespace=shop", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("without pvc: %d", rec.Code)
	}
	// Without any usage: a note, not an error.
	empty := testServer(t)
	get(t, empty.Handler(), "/api/volumes", &resp)
	if resp.Note == "" {
		t.Errorf("no usage: %+v", resp)
	}
}

func TestRelatedRulesNamespaces(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rsGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		dep := store.ObjectRef{GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web"}
		if _, err := tx.UpsertObject(dep, "1", "h", []byte(`{"metadata":{"name":"web"}}`), true, t0); err != nil {
			return err
		}
		if _, err := tx.UpsertObject(dep, "2", "h2", []byte(`{"metadata":{"name":"web"},"spec":{"replicas":2}}`), true, t0.Add(time.Minute)); err != nil {
			return err
		}
		rs := store.ObjectRef{GVR: rsGVR, Kind: "ReplicaSet", Namespace: "shop", Name: "web-1", UID: "uid-rs"}
		owned := `{"metadata":{"name":"web-1","ownerReferences":[{"kind":"Deployment","name":"web","uid":"uid-web","controller":true},{"kind":"Thing","name":"gone","uid":"uid-gone"}]}}`
		if _, err := tx.UpsertObject(rs, "1", "h", []byte(owned), false, t0); err != nil {
			return err
		}
		// Mentions uid-web, but not as owner.
		other := store.ObjectRef{GVR: rsGVR, Kind: "ReplicaSet", Namespace: "shop", Name: "other", UID: "uid-other"}
		if _, err := tx.UpsertObject(other, "1", "h", []byte(`{"metadata":{"name":"other","annotations":{"x":"uid-web"}}}`), false, t0); err != nil {
			return err
		}
		_, _, err := tx.SyncFindings([]checks.Finding{
			{
				Check: "conditions", Severity: "warning", GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web",
				Condition: "Available", Message: `Condition Available=False MinimumReplicasUnavailable: x`,
				Details: map[string]string{"status": "False", "reason": "MinimumReplicasUnavailable"},
			},
			{
				Check: "conditions", Severity: "warning", GVR: deployGVR, Kind: "Deployment", Namespace: "other", Name: "api", UID: "uid-api",
				Condition: "Available", Message: `Condition Available=False MinimumReplicasUnavailable: y`,
				Details: map[string]string{"status": "False", "reason": "MinimumReplicasUnavailable"},
			},
			{
				Check: "conditions", Severity: "warning", GVR: deployGVR, Kind: "Deployment", Namespace: "other", Name: "db", UID: "uid-db",
				Condition: "Available", Message: `Condition Available=False Other: z`,
				Details: map[string]string{"status": "False", "reason": "Other"},
			},
		}, nil, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Now: func() time.Time { return t0.Add(time.Hour) }}).Handler()

	var rel related
	get(t, h, "/api/objects/uid-rs/related", &rel)
	if len(rel.Owners) != 1 || rel.Owners[0].UID != "uid-web" || !slices.Equal(rel.Missing, []string{"Thing gone"}) || len(rel.Owned) != 0 {
		t.Errorf("owners: %+v", rel)
	}
	get(t, h, "/api/objects/uid-web/related", &rel)
	if len(rel.Owned) != 1 || rel.Owned[0].UID != "uid-rs" || len(rel.Owners) != 0 {
		t.Errorf("owned: %+v", rel)
	}

	var open struct{ Findings []Finding }
	get(t, h, "/api/findings?namespace=shop", &open)
	id := ""
	for _, f := range open.Findings {
		if f.Name == "web" {
			id = strconv.FormatInt(f.ID, 10)
		}
	}
	var rules []RuleOption
	get(t, h, "/api/findings/"+id+"/rules", &rules)
	matches := make([]int, 0, len(rules))
	for _, r := range rules {
		matches = append(matches, r.Matches)
	}
	// only this one; in namespace shop; everywhere with the same status and
	// reason (not db); every finding of the check.
	if !slices.Equal(matches, []int{1, 1, 2, 3}) || !strings.HasPrefix(rules[0].YAML, "- check: conditions\n") ||
		!strings.Contains(rules[2].YAML, `message: '^Condition Available=False MinimumReplicasUnavailable(: | \(available |$| ")'`) {
		t.Errorf("rules: %+v", rules)
	}
	// Every rule is valid in a config file.
	for _, r := range rules {
		indented := "ignore:\n  " + strings.ReplaceAll(strings.TrimSpace(r.YAML), "\n", "\n  ") + "\n"
		if _, err := config.Parse([]byte(indented), "x.yaml"); err != nil {
			t.Errorf("%s: %v\n%s", r.Label, err, indented)
		}
	}
	// What the config already hides is not counted.
	cfg, err := config.Parse([]byte("ignore:\n- name: api\n  comment: known\n"), "c.yaml")
	if err != nil {
		t.Fatal(err)
	}
	h2 := (&Server{Store: st, Config: cfg, Now: func() time.Time { return t0.Add(time.Hour) }}).Handler()
	get(t, h2, "/api/findings/"+id+"/rules", &rules)
	if rules[2].Matches != 1 {
		t.Errorf("with config: %+v", rules)
	}
	if rec := get(t, h, "/api/findings/x/rules", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad id: %d", rec.Code)
	}

	var ns []NamespaceSummary
	get(t, h, "/api/namespaces", &ns)
	if len(ns) != 2 || ns[0].Namespace != "other" || ns[0].Levels["WARN"] != 2 || ns[1].Objects != 3 || ns[1].Changes != 1 {
		t.Errorf("namespaces: %+v", ns)
	}
}

func TestEventsAndOpened(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	var resp eventsResponse
	count := func(query string) map[string]int {
		get(t, h, "/api/events?since=24h"+query, &resp)
		kinds := map[string]int{}
		for _, e := range resp.Events {
			kinds[e.Kind]++
		}
		return kinds
	}
	// The condition was there when konmon first saw the object: only
	// with initial=1. 3 findings opened, of which the ignore rule hides
	// one; 1 resolved.
	if kinds := count(""); kinds["condition"] != 0 || kinds["opened"] != 2 || kinds["resolved"] != 1 || kinds["changed"] != 1 {
		t.Errorf("events: %v %+v", kinds, resp.Events)
	}
	if kinds := count("&initial=1&ignored=1"); kinds["condition"] != 1 || kinds["opened"] != 3 {
		t.Errorf("initial and ignored: %v %+v", kinds, resp.Events)
	}
	for i := 1; i < len(resp.Events); i++ {
		if resp.Events[i].At.After(resp.Events[i-1].At) {
			t.Errorf("not newest first: %+v", resp.Events)
		}
	}
	get(t, h, "/api/events?from=2026-10-24T12:01:00Z&until=2026-10-24T12:03:00Z&namespace=shop", &resp)
	if len(resp.Events) != 2 || resp.Events[0].Kind != "resolved" || resp.Events[0].Check != "old" ||
		resp.Events[1].Kind != "changed" || resp.Events[1].Text != "changed: spec.replicas" {
		t.Errorf("window: %+v", resp.Events)
	}
	if kinds := count("&changes=0"); kinds["changed"] != 0 {
		t.Errorf("without changes: %v", kinds)
	}
	if rec := get(t, h, "/api/events?since=x", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad since: %d", rec.Code)
	}
	var open struct{ Findings []Finding }
	get(t, h, "/api/findings", &open)
	if open.Findings[0].Opened7d != 1 || open.Findings[0].OpenedAt != nil { // one opening: no strip
		t.Errorf("opened: %+v", open.Findings)
	}
	// Openings after the time asked for do not count.
	get(t, h, "/api/findings?at=2026-10-24T11:00:00Z", &open)
	if len(open.Findings) != 0 {
		t.Errorf("before: %+v", open.Findings)
	}
}

func TestTruncatedAt(t *testing.T) {
	list := make([]store.Event, 0, maxEvents+2)
	for i := range maxEvents + 1 {
		list = append(list, store.Event{Kind: "condition", At: t0.Add(-time.Duration(i) * time.Second)})
	}
	list = append(list, store.Event{Kind: "opened", At: t0.Add(-time.Hour)})
	if got := truncatedAt(list); !got.Equal(t0.Add(-maxEvents * time.Second)) {
		t.Errorf("got %v", got)
	}
	if got := truncatedAt(list[:maxEvents]); !got.IsZero() {
		t.Errorf("complete: %v", got)
	}
}

func TestCompareAndAt(t *testing.T) {
	h := testServer(t).Handler()
	// Two revisions: replicas 1 (t0), 3 (t0+1m).
	var rev revisionDetail
	get(t, h, "/api/objects/uid-web/revisions/2?base=1", &rev)
	if rev.Previous != "1" || !strings.Contains(rev.Diff, "+  replicas: 3") {
		t.Errorf("compare: %+v", rev)
	}
	// A newer base: still from the older to the newer one.
	var newer revisionDetail
	get(t, h, "/api/objects/uid-web/revisions/1?base=2", &newer)
	if newer.Previous != "2" || !strings.Contains(newer.Diff, "-  replicas: 1\n+  replicas: 3") || !strings.HasPrefix(newer.Diff, "--- resourceVersion 1\n") {
		t.Errorf("newer base: %+v", newer)
	}
	if rec := get(t, h, "/api/objects/uid-web/revisions/2?base=9", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing base: %d", rec.Code)
	}
	var at revisionDetail
	get(t, h, "/api/objects/uid-web/at?t=2026-10-24T12:00:30Z", &at)
	if at.ResourceVersion != "1" || !strings.Contains(at.Diff, "-  replicas: 1\n+  replicas: 3") {
		t.Errorf("at: %+v", at)
	}
	if rec := get(t, h, "/api/objects/uid-web/at?t=2026-10-23T00:00:00Z", nil); rec.Code != http.StatusNotFound {
		t.Errorf("before the first revision: %d", rec.Code)
	}
	if rec := get(t, h, "/api/objects/uid-web/at?t=noon", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad t: %d", rec.Code)
	}
	var sum summary
	get(t, h, "/api/summary", &sum)
	if !sum.LastWrite.Equal(t0.Add(time.Minute)) {
		t.Errorf("last write: %v", sum.LastWrite)
	}
}

func TestServiceSelector(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "services"}, Kind: "Service", Namespace: "shop", Name: "web", UID: "uid-svc"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		_, err := tx.UpsertObject(svc, "1", "h", []byte(`{"metadata":{"labels":{"team":"a"}},"spec":{"selector":{"app":"web","tier":"fe"}}}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var d objectDetail
	get(t, (&Server{Store: st}).Handler(), "/api/objects/uid-svc", &d)
	if d.Selector != "app=web,tier=fe" || d.Labels["team"] != "a" {
		t.Errorf("got %+v", d)
	}
}

func TestObjectLabelsAndContains(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for i, obj := range []string{
			`{"metadata":{"labels":{"app":"web","tier":"fe"}},"spec":{"containers":[{"image":"nginx:1.27"}]}}`,
			`{"metadata":{"labels":{"app":"web","tier":"db"}},"spec":{"containers":[{"image":"postgres:17"}]}}`,
			`{"metadata":{"annotations":{"url":"a=1\u0026b=2"}},"spec":{"containers":[{"image":"nginx:1.27"}]}}`,
		} {
			ref := store.ObjectRef{GVR: pods, Kind: "Pod", Namespace: "shop", Name: "p" + strconv.Itoa(i), UID: "u" + strconv.Itoa(i)}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(obj), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	names := func(query string) []string {
		var list struct {
			Objects []Object
			Total   int
		}
		get(t, h, "/api/objects?"+query, &list)
		out := make([]string, 0, len(list.Objects))
		for _, o := range list.Objects {
			out = append(out, o.Name)
		}
		if list.Total != len(out) {
			t.Errorf("%s: total %d, %d rows", query, list.Total, len(out))
		}
		return out
	}
	for query, want := range map[string][]string{
		"labels=app%3Dweb":                    {"p0", "p1"},
		"labels=app%3Dweb,tier!%3Ddb":         {"p0"},
		"labels=!app":                         {"p2"},
		"contains=nginx:1.27":                 {"p0", "p2"},
		"contains=nginx:1.27&labels=app":      {"p0"},
		"contains=NGINX":                      {},
		"contains=a%3D1%26b%3D2":              {"p2"},
		"labels=app%3Dweb&sort=name&dir=desc": {"p1", "p0"},
	} {
		if got := names(query); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", query, got, want)
		}
	}
	if rec := get(t, h, "/api/objects?labels=a%3D%3D%3D", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad selector: %d", rec.Code)
	}
}

func TestStaticFiles(t *testing.T) {
	h := testServer(t).Handler()
	for path, want := range map[string]string{
		"/":           "text/html",
		"/lib.js":     "text/javascript",
		"/main.js":    "text/javascript",
		"/style.css":  "text/css",
		"/index.html": "", // redirects to /
	} {
		rec := get(t, h, path, nil)
		got := rec.Header().Get("Content-Type")
		if want == "" {
			if rec.Code != http.StatusMovedPermanently {
				t.Errorf("%s: %d", path, rec.Code)
			}
			continue
		}
		if rec.Code != http.StatusOK || !strings.HasPrefix(got, want) {
			t.Errorf("%s: %d %s, want %s", path, rec.Code, got, want)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no CSP", path)
		}
	}
}

func TestOverview(t *testing.T) {
	h := testServer(t).Handler()
	var o overview
	get(t, h, "/api/overview", &o)
	// The test server: 2 open findings (WARN conditions, INFO ignored by
	// the config), a Deployment and a Pod, 1 change after the first seen.
	// The Pod has no status: a problem.
	if o.Levels["WARN"] != 1 || o.Levels["INFO"] != 0 || len(o.Checks) != 1 || o.Checks[0].Check != "conditions" ||
		o.Opened24h != 3 || o.Pods != 1 || o.PodProblemCount != 1 || len(o.PodProblems) != 1 || o.Changes24h != 1 || o.Changes1h != 1 ||
		o.VolumeNote == "" || !o.LastWrite.Equal(t0.Add(time.Minute)) || len(o.Nodes) != 0 || len(o.Coverage) != 7 ||
		o.Coverage[1].Table != "revisions" || o.Coverage[1].Rows != 2 || !o.Coverage[1].Newest.Equal(t0.Add(time.Minute)) {
		t.Errorf("got %+v", o)
	}
}

func TestChangesCompleteFrom(t *testing.T) {
	full := changePage{Changes: make([]Change, maxEvents+1)}
	full.Changes[maxEvents].ObservedAt = t0
	if got := changesCompleteFrom(full); !got.Equal(t0) {
		t.Errorf("full: %v", got)
	}
	partial := changePage{Partial: true, Next: formatCursor(store.Cursor{At: t0.Add(time.Minute), RowID: 7})}
	if got := changesCompleteFrom(partial); !got.Equal(t0.Add(time.Minute)) {
		t.Errorf("partial: %v", got)
	}
	if got := changesCompleteFrom(changePage{Changes: make([]Change, 3), Next: "x"}); !got.IsZero() {
		t.Errorf("complete: %v", got)
	}
}

// TestScriptsListed: every script of the UI is loaded by index.html (they
// share one scope, in the order listed).
func TestScriptsListed(t *testing.T) {
	index, err := static.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := static.ReadDir("static")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".js") && !strings.Contains(string(index), `<script src="`+e.Name()+`"></script>`) {
			t.Errorf("%s is not loaded by index.html", e.Name())
		}
	}
	if strings.Index(string(index), `src="lib.js"`) > strings.Index(string(index), `src="main.js"`) {
		t.Error("lib.js must come before main.js")
	}
}

func TestFindingsHistory(t *testing.T) {
	h := testServer(t).Handler()
	var resp struct {
		Points []HistoryPoint
		Oldest time.Time
	}
	// now is t0+1h; findings opened at t0, "old" (CRIT) resolved at t0+2m,
	// the INFO one is ignored by the config.
	get(t, h, "/api/findings/history?since=2h", &resp)
	if len(resp.Points) != 61 || !resp.Oldest.Equal(t0) {
		t.Fatalf("got %d points, oldest %v", len(resp.Points), resp.Oldest)
	}
	at := func(i int) map[string]int { return resp.Points[i].Levels }
	// Point 30 is t0-1h+1h = t0: all open but the ignored one; point 31
	// (t0+2m) after "old" was resolved; the last one at t0+1h.
	if at(30)["CRIT"] != 1 || at(30)["WARN"] != 1 || at(30)["INFO"] != 0 || at(31)["CRIT"] != 0 || at(60)["WARN"] != 1 || len(at(0)) != 0 {
		t.Errorf("points: %v %v %v %v", at(0), at(30), at(31), at(60))
	}
	if rec := get(t, h, "/api/findings/history?since=1000h", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("too long: %d", rec.Code)
	}
}

func TestSummaryLive(t *testing.T) {
	s := testServer(t)
	s.Live = true
	var sum struct{ Live bool }
	get(t, s.Handler(), "/api/summary", &sum)
	if !sum.Live {
		t.Error("live not reported")
	}
}

func TestLimit(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	s := &Server{MaxConcurrent: 1}
	h := s.limit(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		started <- struct{}{}
		<-release
	}))
	go h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/a", nil))
	<-started
	// A second API request waits; it ends when its client goes.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/b", nil))
		close(done)
	}()
	select {
	case <-started:
		t.Fatal("second request ran while the first held the slot")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	<-done
	// Static files are not limited.
	go h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/lib.js", nil))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("static file waited")
	}
	close(release)
}

// TestOverviewHot: the findings opened in the last hour count, also one
// resolved since; not INFO ones.
func TestOverviewHot(t *testing.T) {
	var o struct{ Hot []hotNamespace }
	get(t, testServer(t).Handler(), "/api/overview", &o)
	if len(o.Hot) != 1 || o.Hot[0] != (hotNamespace{Namespace: "shop", Opened: 2}) {
		t.Errorf("hot: %+v", o.Hot)
	}
}

func TestTimedLogsSlowRequests(t *testing.T) {
	old := slowRequest
	slowRequest = 200 * time.Millisecond
	t.Cleanup(func() { slowRequest = old })
	var buf bytes.Buffer
	s := &Server{Log: slog.New(slog.NewTextHandler(&buf, nil))}
	slow := false
	h := s.timed(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if slow {
			time.Sleep(slowRequest + 10*time.Millisecond)
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/fast", nil))
	slow = true
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/pods?node=a", nil))
	if out := buf.String(); strings.Contains(out, "/api/fast") || !strings.Contains(out, `path=/api/pods query="node=a"`) {
		t.Errorf("log: %s", out)
	}
}

func TestRevisionPaths(t *testing.T) {
	var rp []RevisionPaths
	h := testServer(t).Handler()
	get(t, h, "/api/objects/uid-web/revisionpaths", &rp)
	if len(rp) != 2 || rp[0].ResourceVersion != "2" || !slices.Equal(rp[0].Paths, []string{"spec.replicas"}) || rp[0].StatusOnly || !rp[1].First {
		t.Errorf("got %+v", rp)
	}
	// limit=1: the oldest listed is still compared with the one before.
	get(t, h, "/api/objects/uid-web/revisionpaths?limit=1", &rp)
	if len(rp) != 1 || rp[0].First || len(rp[0].Paths) != 1 {
		t.Errorf("limit 1: %+v", rp)
	}
}

// TestFindingsSearch: q matches all words in message, check, kind,
// namespace or name, case-insensitive; limit cuts; ignored ones are left
// out of a search.
func TestFindingsSearch(t *testing.T) {
	h := testServer(t).Handler()
	var resp struct{ Findings []Finding }
	get(t, h, "/api/findings?q=AVAILABLE+shop", &resp)
	if len(resp.Findings) != 1 || resp.Findings[0].Check != "conditions" {
		t.Errorf("q: %+v", resp.Findings)
	}
	get(t, h, "/api/findings?q=limit", &resp)
	if len(resp.Findings) != 0 {
		t.Errorf("ignored in a search: %+v", resp.Findings)
	}
	get(t, h, "/api/findings?q=web&limit=1", &resp)
	if len(resp.Findings) != 1 {
		t.Errorf("limit: %+v", resp.Findings)
	}
}

func TestSparks(t *testing.T) {
	since := t0
	now := t0.Add(42 * 4 * time.Hour)
	k := usage.Key{Namespace: "shop", Kind: "Deployment", Workload: "web", Container: "app"}
	buckets := []usage.Bucket{
		{Key: k, Start: t0, Samples: 2, CPUSum: 0.5, MemMax: 3 << 20},                  // bin 0: 0.25 cores
		{Key: k, Start: t0.Add(time.Hour), Samples: 1, CPUSum: 0.75, MemMax: 5 << 20},  // bin 0 too
		{Key: k, Start: t0.Add(41*4*time.Hour + time.Hour), Samples: 1, CPUSum: 0.002}, // the last bin
		{Key: k, Start: now, Samples: 1, CPUSum: 9},                                    // after the window
	}
	sp := sparks(buckets, since, now)[k]
	if sp == nil || len(sp.CPU) != sparkBins || sp.CPU[0] != 500 || sp.Memory[0] != 5 || sp.CPU[1] != -1 || sp.CPU[41] != 2 {
		t.Errorf("got %+v", sp)
	}
	// A day: 24 bins of an hour, not 42 half empty ones.
	if sp := sparks(buckets, t0, t0.Add(24*time.Hour))[k]; sp == nil || len(sp.CPU) != 24 {
		t.Errorf("day: %+v", sp)
	}
}

// TestConditionsNow: the object API returns the current conditions (from
// the conditions table, not the pruned history).
func TestConditionsNow(t *testing.T) {
	var d struct{ ConditionsNow []CurrentCondition }
	get(t, testServer(t).Handler(), "/api/objects/uid-web", &d)
	if len(d.ConditionsNow) != 1 || d.ConditionsNow[0].Type != "Available" || d.ConditionsNow[0].Status != "False" {
		t.Errorf("got %+v", d.ConditionsNow)
	}
}

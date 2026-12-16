package web

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestQuotaInfo(t *testing.T) {
	quota := `{"spec":{"hard":{"pods":"10"},"scopes":["NotBestEffort"],
		"scopeSelector":{"matchExpressions":[{"scopeName":"PriorityClass","operator":"In","values":["high","mid"]}]}},
		"status":{"hard":{"pods":"10","requests.cpu":"2","requests.memory":"1Gi","count/jobs.batch":"0","services":"0"},
		"used":{"pods":"9","requests.cpu":"500m","requests.memory":"1536Mi","count/jobs.batch":"0"}}}`
	q := quotaInfo("resourcequotas", []byte(quota))
	if q == nil || q.Pending || len(q.Items) != 5 || len(q.Scopes) != 2 || q.Scopes[1] != "PriorityClass In (high, mid)" {
		t.Fatalf("%+v", q)
	}
	want := map[string]float64{"pods": 90, "requests.cpu": 25, "requests.memory": 150, "count/jobs.batch": -1, "services": -1}
	for _, i := range q.Items {
		if i.Percent != want[i.Resource] {
			t.Errorf("%s: %v", i.Resource, i.Percent)
		}
	}
	if q.Items[0].Resource != "count/jobs.batch" || q.Items[2].Used != "500m" {
		t.Errorf("order or used: %+v", q.Items)
	}
	// Not computed yet: spec.hard.
	pending := quotaInfo("resourcequotas", []byte(`{"spec":{"hard":{"pods":"10"}}}`))
	if pending == nil || !pending.Pending || len(pending.Items) != 1 || pending.Items[0].Percent != -1 || pending.Items[0].Spec != "10" {
		t.Errorf("pending: %+v", pending)
	}
	// Spec changed and extended, the controller not caught up; hard
	// lowered below used; used not known yet; hard 0 with one used.
	changed := `{"spec":{"hard":{"pods":"20","services":"5","secrets":"1","configmaps":"0"}},
		"status":{"hard":{"pods":"10","secrets":"1","configmaps":"0"},"used":{"pods":"12","configmaps":"1"}}}`
	got := map[string]QuotaItem{}
	for _, i := range quotaInfo("resourcequotas", []byte(changed)).Items {
		got[i.Resource] = i
	}
	if i := got["pods"]; i.Spec != "20" || i.Hard != "10" || !i.Over || i.Percent != 120 {
		t.Errorf("pods: %+v", i)
	}
	if i := got["services"]; i.Spec != "5" || i.Hard != "" || i.Percent != -1 {
		t.Errorf("services: %+v", i)
	}
	if i := got["secrets"]; i.Spec != "" || i.Used != "" || i.Percent != -1 || i.Over {
		t.Errorf("secrets: %+v", i)
	}
	if i := got["configmaps"]; !i.Over || i.Percent != -1 {
		t.Errorf("configmaps: %+v", i)
	}
	exists := quotaInfo("resourcequotas", []byte(`{"spec":{"scopeSelector":{"matchExpressions":[{"scopeName":"PriorityClass","operator":"Exists"}]}}}`))
	if !slices.Equal(exists.Scopes, []string{"PriorityClass Exists"}) {
		t.Errorf("exists: %q", exists.Scopes)
	}
	if quotaInfo("services", []byte(quota)) != nil {
		t.Error("a Service")
	}
}

func TestLimitRange(t *testing.T) {
	lr := `{"spec":{"limits":[{"type":"Container","default":{"cpu":"500m","memory":"512Mi"},"defaultRequest":{"cpu":"100m"},"max":{"memory":"2Gi"},"maxLimitRequestRatio":{"cpu":"4"}},
		{"type":"PersistentVolumeClaim","min":{"storage":"1Gi"}}]}}`
	items := limitRange("limitranges", []byte(lr))
	if len(items) != 3 || items[0] != (LimitItem{Type: "Container", Resource: "cpu", Default: "500m", DefaultRequest: "100m", MaxRatio: "4"}) ||
		items[1] != (LimitItem{Type: "Container", Resource: "memory", Default: "512Mi", Max: "2Gi"}) ||
		items[2] != (LimitItem{Type: "PersistentVolumeClaim", Resource: "storage", Min: "1Gi"}) {
		t.Errorf("%+v", items)
	}
	if limitRange("pods", []byte(lr)) != nil {
		t.Error("a Pod")
	}
}

func TestQuotas(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, ns := range []string{"shop", "other"} {
			ref := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "resourcequotas"}, Kind: "ResourceQuota", Namespace: ns, Name: "q", UID: "uid-" + ns}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(`{"status":{"hard":{"pods":"2"},"used":{"pods":"2"}}}`), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	if rec := get(t, h, "/api/quotas", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("no namespace: %d", rec.Code)
	}
	var got []QuotaInfo
	get(t, h, "/api/quotas?namespace=shop", &got)
	if len(got) != 1 || got[0].UID != "uid-shop" || got[0].Name != "q" || got[0].Items[0].Percent != 100 {
		t.Errorf("%+v", got)
	}
}

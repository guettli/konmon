package web

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestServiceReferences(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	gvr := func(group, resource string) schema.GroupVersionResource {
		return schema.GroupVersionResource{Group: group, Version: "v1", Resource: resource}
	}
	objects := []struct {
		gvr                 schema.GroupVersionResource
		kind, ns, name, uid string
		body                string
	}{
		{gvr("", "services"), "Service", "shop", "web", "uid-svc", `{}`},
		{gvr("networking.k8s.io", "ingresses"), "Ingress", "shop", "front", "uid-ing", `{"spec":{"defaultBackend":{"service":{"name":"web"}},
			"rules":[{"host":"shop.example","http":{"paths":[{"path":"/","backend":{"service":{"name":"web","port":{"name":"http"}}}},{"path":"/api","backend":{"service":{"name":"api"}}}]}},
			{"http":{"paths":[{"path":"/x","backend":{"service":{"name":"web","port":{"number":8080}}}}]}}]}}`},
		// Deleted: not listed.
		{gvr("networking.k8s.io", "ingresses"), "Ingress", "shop", "old", "uid-ing-old", `{"spec":{"defaultBackend":{"service":{"name":"web"}}}}`},
		// Same name, another namespace: not this Service.
		{gvr("networking.k8s.io", "ingresses"), "Ingress", "other", "front", "uid-ing2", `{"spec":{"defaultBackend":{"service":{"name":"web"}}}}`},
		{
			gvr("admissionregistration.k8s.io", "validatingwebhookconfigurations"), "ValidatingWebhookConfiguration", "", "checks", "uid-vwc",
			`{"webhooks":[{"name":"a.example","clientConfig":{"service":{"namespace":"shop","name":"web"}}},{"name":"b.example","clientConfig":{"url":"https://x"}}]}`,
		},
		{
			gvr("admissionregistration.k8s.io", "mutatingwebhookconfigurations"), "MutatingWebhookConfiguration", "", "inject", "uid-mwc",
			`{"webhooks":[{"name":"m.example","clientConfig":{"service":{"namespace":"other","name":"web"}}},{"name":"n.example","clientConfig":{"service":{"namespace":"shop","name":"web"}}}]}`,
		},
		{gvr("apiregistration.k8s.io", "apiservices"), "APIService", "", "v1.", "uid-core", `{"spec":{"version":"v1","service":{"namespace":"shop","name":"web"}}}`},
		{
			gvr("apiregistration.k8s.io", "apiservices"), "APIService", "", "v1beta1.metrics.k8s.io", "uid-api",
			`{"spec":{"group":"metrics.k8s.io","version":"v1beta1","service":{"namespace":"shop","name":"web"}}}`,
		},
		{gvr("apiregistration.k8s.io", "apiservices"), "APIService", "", "v1.apps", "uid-local", `{"spec":{"group":"apps","version":"v1"}}`},
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, o := range objects {
			ref := store.ObjectRef{GVR: o.gvr, Kind: o.kind, Namespace: o.ns, Name: o.name, UID: o.uid}
			if _, err := tx.UpsertObject(ref, "1", o.uid, []byte(o.body), false, t0); err != nil {
				return err
			}
		}
		return tx.MarkDeleted("uid-ing-old", t0)
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	var users []User
	get(t, h, "/api/objects/uid-svc/referencedby", &users)
	got := make([]string, 0, len(users))
	for _, u := range users {
		got = append(got, u.Kind+" "+u.Name+": "+strings.Join(u.How, ", "))
	}
	want := []string{
		"Ingress front: default backend, shop.example/ → http, */x → 8080",
		"ValidatingWebhookConfiguration checks: webhook a.example",
		"MutatingWebhookConfiguration inject: webhook n.example",
		"APIService v1.: serves v1",
		"APIService v1beta1.metrics.k8s.io: serves metrics.k8s.io/v1beta1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	var none []User
	get(t, h, "/api/objects/uid-ing/referencedby", &none)
	if len(none) != 0 {
		t.Errorf("an Ingress: %+v", none)
	}
	var d objectDetail
	get(t, h, "/api/objects/uid-api", &d)
	if d.APIService == nil || *d.APIService != (APIServiceInfo{GroupVersion: "metrics.k8s.io/v1beta1", Service: "shop/web", ServiceUID: "uid-svc"}) {
		t.Errorf("apiservice: %+v", d.APIService)
	}
	var local objectDetail
	get(t, h, "/api/objects/uid-local", &local)
	if local.APIService == nil || *local.APIService != (APIServiceInfo{GroupVersion: "apps/v1"}) {
		t.Errorf("local: %+v", local.APIService)
	}
	// A deleted Service: what calls one of its name now is not its.
	err = st.Update(ctx, func(tx *store.Tx) error { return tx.MarkDeleted("uid-svc", t0.Add(time.Minute)) })
	if err != nil {
		t.Fatal(err)
	}
	var deleted []User
	get(t, h, "/api/objects/uid-svc/referencedby", &deleted)
	if len(deleted) != 0 {
		t.Errorf("deleted: %+v", deleted)
	}
}

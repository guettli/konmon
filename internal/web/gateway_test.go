package web

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestGatewayAPI(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	gw := func(resource string) schema.GroupVersionResource {
		return schema.GroupVersionResource{Group: gatewayGroup, Version: "v1", Resource: resource}
	}
	core := func(resource string) schema.GroupVersionResource {
		return schema.GroupVersionResource{Version: "v1", Resource: resource}
	}
	objects := []struct {
		gvr                 schema.GroupVersionResource
		kind, ns, name, uid string
		body                string
	}{
		{gw("gatewayclasses"), "GatewayClass", "", "cilium", "uid-class", `{}`},
		{gw("gateways"), "Gateway", "infra", "public", "uid-gw", `{"spec":{"gatewayClassName":"cilium","listeners":[
			{"name":"https","port":443,"protocol":"HTTPS","hostname":"*.example.com","tls":{"certificateRefs":[{"name":"wildcard"},{"kind":"Certificate","group":"cert-manager.io","name":"x"}]}},
			{"name":"http","port":80,"protocol":"HTTP"}]},
			"status":{"addresses":[{"value":"1.2.3.4"}],"listeners":[{"name":"https","attachedRoutes":2,"conditions":[
			{"type":"Programmed","status":"True"},{"type":"ResolvedRefs","status":"False","reason":"InvalidCertificateRef","message":"no secret"},{"type":"Conflicted","status":"False"}]}],
			"conditions":[{"type":"Accepted","status":"True"},{"type":"Programmed","status":"False","reason":"AddressNotAssigned","message":"pending"}]}}`},
		{core("secrets"), "Secret", "infra", "wildcard", "uid-secret", `{}`},
		{core("services"), "Service", "shop", "web", "uid-svc", `{}`},
		{gw("httproutes"), "HTTPRoute", "shop", "web", "uid-route", `{"spec":{"hostnames":["shop.example.com"],
			"parentRefs":[{"name":"public","namespace":"infra","sectionName":"https"},{"name":"missing"}],
			"rules":[{"matches":[{"path":{"type":"PathPrefix","value":"/"}}],"backendRefs":[{"name":"web","port":80,"weight":90},{"name":"web-canary","port":80,"weight":10}]},
			{"matches":[{"method":"POST","path":{"value":"/api"}}],"backendRefs":[{"name":"web","port":8080}]}]},
			"status":{"parents":[{"parentRef":{"name":"public","namespace":"infra","sectionName":"https"},"conditions":[
			{"type":"Accepted","status":"True"},{"type":"ResolvedRefs","status":"False","reason":"BackendNotFound","message":"web-canary"}]}]}}`},
		// From another namespace.
		{gw("grpcroutes"), "GRPCRoute", "other", "rpc", "uid-grpc", `{"spec":{"parentRefs":[{"group":"","kind":"Service","name":"mesh"}],
			"rules":[{"matches":[{"method":{"service":"shop.Cart","method":"Add"}}],"backendRefs":[{"name":"web","namespace":"shop","port":9000}]},
			{"matches":[{"method":{"service":"shop.Admin"}}]}]},
			"status":{"parents":[{"parentRef":{"group":"","kind":"Service","name":"mesh"},"controllerName":"a","conditions":[{"type":"Accepted","status":"True"}]},
			{"parentRef":{"group":"","kind":"Service","name":"mesh"},"controllerName":"b","conditions":[{"type":"PartiallyInvalid","status":"True","reason":"X"}]}]}}`},
		{core("services"), "Service", "other", "mesh", "uid-mesh", `{}`},
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, o := range objects {
			ref := store.ObjectRef{GVR: o.gvr, Kind: o.kind, Namespace: o.ns, Name: o.name, UID: o.uid}
			if _, err := tx.UpsertObject(ref, "1", o.uid, []byte(o.body), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	var route objectDetail
	get(t, h, "/api/objects/uid-route", &route)
	r := route.Route
	if r == nil || !slices.Equal(r.Hostnames, []string{"shop.example.com"}) || len(r.Parents) != 2 || len(r.Backends) != 3 {
		t.Fatalf("route: %+v", r)
	}
	if p := r.Parents[0]; p.Ref != "Gateway infra/public (https)" || p.UID != "uid-gw" || !p.Problem ||
		!slices.Equal(p.Conditions, []string{"Accepted=True", "ResolvedRefs=False BackendNotFound: web-canary"}) {
		t.Errorf("parent: %+v", p)
	}
	if p := r.Parents[1]; p.Ref != "Gateway shop/missing" || p.UID != "" || len(p.Conditions) != 0 {
		t.Errorf("missing parent: %+v", p)
	}
	backends := make([]string, 0, len(r.Backends))
	for _, b := range r.Backends {
		backends = append(backends, b.Rule+" | "+b.Backend+" | "+b.UID+" | "+strings.Repeat("*", int(b.Weight)/10))
	}
	want := []string{
		"1: / | Service shop/web:80 | uid-svc | *********",
		"1: / | Service shop/web-canary:80 |  | *",
		"2: POST /api | Service shop/web:8080 | uid-svc | ",
	}
	if !slices.Equal(backends, want) {
		t.Errorf("backends:\n%s", strings.Join(backends, "\n"))
	}
	var gateway objectDetail
	get(t, h, "/api/objects/uid-gw", &gateway)
	g := gateway.Gateway
	if g == nil || g.Class != "cilium" || g.ClassUID != "uid-class" || !slices.Equal(g.Addresses, []string{"1.2.3.4"}) || len(g.Listeners) != 2 {
		t.Fatalf("gateway: %+v", g)
	}
	l := g.Listeners[0]
	if l.Hostname != "*.example.com" || *l.AttachedRoutes != 2 || len(l.Certificates) != 2 || l.Certificates[0].UID != "uid-secret" ||
		l.Certificates[1].Kind != "Certificate" || !slices.Equal(l.Problems, []string{"ResolvedRefs=False InvalidCertificateRef: no secret"}) {
		t.Errorf("listener: %+v", l)
	}
	if !slices.Equal(g.Problems, []string{"Programmed=False AddressNotAssigned: pending"}) {
		t.Errorf("gateway problems: %q", g.Problems)
	}
	var grpc objectDetail
	get(t, h, "/api/objects/uid-grpc", &grpc)
	gr := grpc.Route
	if gr == nil || len(gr.Parents) != 1 || gr.Parents[0].UID != "uid-mesh" || !gr.Parents[0].Problem ||
		!slices.Equal(gr.Parents[0].Conditions, []string{"a: Accepted=True", "b: PartiallyInvalid=True X"}) {
		t.Fatalf("grpc parents: %+v", gr)
	}
	if len(gr.Backends) != 2 || gr.Backends[0].Rule != "1: shop.Cart/Add" || gr.Backends[1].Rule != "2: shop.Admin" || gr.Backends[1].Backend != "" {
		t.Errorf("grpc backends: %+v", gr.Backends)
	}
	if b := r.Backends[1]; !b.Linkable || b.UID != "" || b.NoPort {
		t.Errorf("not stored backend: %+v", b)
	}
	if g.Listeners[1].AttachedRoutes != nil {
		t.Errorf("no status: %+v", g.Listeners[1])
	}
	var users []User
	get(t, h, "/api/objects/uid-svc/referencedby", &users)
	got := make([]string, 0, len(users))
	for _, u := range users {
		got = append(got, u.Kind+" "+u.Name+": "+strings.Join(u.How, ", "))
	}
	want = []string{
		"HTTPRoute web: backend of rule 1 → 80, backend of rule 2 → 8080",
		"GRPCRoute rpc: backend of rule 1 → 9000 (from another namespace: needs a ReferenceGrant)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("referenced by:\n%s", strings.Join(got, "\n"))
	}
}

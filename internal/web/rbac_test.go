package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestGrantedVia(t *testing.T) {
	sa := func(ns, name string) rbacv1.Subject {
		return rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Namespace: ns, Name: name}
	}
	group := func(name string) rbacv1.Subject { return rbacv1.Subject{Kind: rbacv1.GroupKind, Name: name} }
	for _, tc := range []struct {
		subjects  []rbacv1.Subject
		bindingNS string
		want      string
	}{
		{[]rbacv1.Subject{sa("shop", "app")}, "", "ServiceAccount"},
		{[]rbacv1.Subject{sa("", "app")}, "shop", "ServiceAccount"}, // a RoleBinding's namespace
		{[]rbacv1.Subject{sa("", "app")}, "other", ""},
		{[]rbacv1.Subject{sa("other", "app")}, "", ""},
		{[]rbacv1.Subject{group("system:serviceaccounts:shop"), sa("shop", "app")}, "", "ServiceAccount"},
		{[]rbacv1.Subject{group("system:serviceaccounts:other")}, "", ""},
		{[]rbacv1.Subject{group("system:serviceaccounts")}, "", "Group system:serviceaccounts"},
		{[]rbacv1.Subject{group("system:authenticated"), {Kind: rbacv1.UserKind, Name: "system:serviceaccount:shop:app"}}, "", "User system:serviceaccount:shop:app"},
	} {
		if got := grantedVia(tc.subjects, tc.bindingNS, "shop", "app"); got != tc.want {
			t.Errorf("%v in %q: got %q, want %q", tc.subjects, tc.bindingNS, got, tc.want)
		}
	}
}

func TestBindings(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	rbac := func(resource string) schema.GroupVersionResource {
		return schema.GroupVersionResource{Group: rbacv1.GroupName, Version: "v1", Resource: resource}
	}
	objects := []struct {
		gvr                 schema.GroupVersionResource
		kind, ns, name, uid string
		body                string
	}{
		{schema.GroupVersionResource{Version: "v1", Resource: "serviceaccounts"}, "ServiceAccount", "shop", "app", "uid-sa", `{}`},
		{rbac("roles"), "Role", "shop", "reader", "uid-role", `{}`},
		{rbac("clusterroles"), "ClusterRole", "", "view", "uid-view", `{}`},
		{
			rbac("rolebindings"), "RoleBinding", "shop", "read", "uid-rb",
			`{"roleRef":{"kind":"Role","name":"reader"},"subjects":[{"kind":"ServiceAccount","name":"app"},{"kind":"User","name":"bob"}]}`,
		},
		{
			rbac("rolebindings"), "RoleBinding", "other", "gone", "uid-rb2",
			`{"roleRef":{"kind":"Role","name":"nope"},"subjects":[{"kind":"ServiceAccount","namespace":"shop","name":"app"}]}`,
		},
		{
			rbac("clusterrolebindings"), "ClusterRoleBinding", "", "all-sa", "uid-crb",
			`{"roleRef":{"kind":"ClusterRole","name":"view"},"subjects":[{"kind":"Group","name":"system:serviceaccounts"}]}`,
		},
		{
			rbac("clusterrolebindings"), "ClusterRoleBinding", "", "by-user", "uid-crb3",
			`{"roleRef":{"kind":"ClusterRole","name":"view"},"subjects":[{"kind":"User","name":"system:serviceaccount:shop:app"}]}`,
		},
		{
			rbac("clusterrolebindings"), "ClusterRoleBinding", "", "everyone", "uid-crb4",
			`{"roleRef":{"kind":"ClusterRole","name":"view"},"subjects":[{"kind":"Group","name":"system:authenticated"}]}`,
		},
		{
			rbac("clusterrolebindings"), "ClusterRoleBinding", "", "unrelated", "uid-crb2",
			`{"roleRef":{"kind":"ClusterRole","name":"view"},"subjects":[{"kind":"ServiceAccount","namespace":"other","name":"app"}]}`,
		},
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
	var grants []Grant
	get(t, h, "/api/objects/uid-sa/bindings", &grants)
	got := make([]string, 0, len(grants))
	for _, g := range grants {
		got = append(got, strings.Join([]string{g.Binding.Namespace, g.Binding.Name, g.Role.Name, g.Role.UID, g.Via, missingText(g.Role.Missing)}, "|"))
	}
	want := []string{
		"|by-user|view|uid-view|User system:serviceaccount:shop:app|",
		"other|gone|nope||ServiceAccount|missing",
		"shop|read|reader|uid-role|ServiceAccount|",
		"|all-sa|view|uid-view|Group system:serviceaccounts|",
		"|everyone|view|uid-view|Group system:authenticated|",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	var d objectDetail
	get(t, h, "/api/objects/uid-rb", &d)
	if d.Binding == nil || d.Binding.Role.UID != "uid-role" || len(d.Binding.Subjects) != 2 ||
		d.Binding.Subjects[0] != (Subject{Kind: "ServiceAccount", Namespace: "shop", Name: "app", UID: "uid-sa"}) ||
		d.Binding.Subjects[1] != (Subject{Kind: "User", Name: "bob"}) {
		t.Errorf("binding: %+v", d.Binding)
	}
	var saDetail objectDetail
	get(t, h, "/api/objects/uid-sa", &saDetail)
	if saDetail.Binding != nil {
		t.Errorf("a ServiceAccount is no binding: %+v", saDetail.Binding)
	}
	// Not a ServiceAccount: none.
	var none []Grant
	get(t, h, "/api/objects/uid-role/bindings", &none)
	if len(none) != 0 {
		t.Errorf("role: %+v", none)
	}
}

func missingText(missing bool) string {
	if missing {
		return "missing"
	}
	return ""
}

func TestRoleOfNotStored(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	// konmon stores no Roles: one not stored is not missing.
	r, err := (&Server{Store: st}).roleOf(ctx, "shop", rbacv1.RoleRef{Kind: "Role", Name: "reader"}, map[schema.GroupResource]bool{})
	if err != nil || r.Missing || r.UID != "" {
		t.Errorf("%+v %v", r, err)
	}
}

// Two ServiceAccount pages at once with konmon run's pool of two
// connections: no query waits inside a scan for another connection.
func TestBindingsPool(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	gvr := schema.GroupVersionResource{Group: rbacv1.GroupName, Version: "v1", Resource: "clusterrolebindings"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		sa := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "serviceaccounts"}, Kind: "ServiceAccount", Namespace: "shop", Name: "app", UID: "uid-sa"}
		if _, err := tx.UpsertObject(sa, "1", "h", []byte(`{}`), false, t0); err != nil {
			return err
		}
		for i := range 50 {
			name := fmt.Sprintf("b%d", i)
			ref := store.ObjectRef{GVR: gvr, Kind: "ClusterRoleBinding", Name: name, UID: "uid-" + name}
			body := `{"roleRef":{"kind":"ClusterRole","name":"r"},"subjects":[{"kind":"ServiceAccount","namespace":"shop","name":"app"}]}`
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(body), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	live, err := store.OpenLive(ctx, path, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close() }()
	h := (&Server{Store: live}).Handler()
	done := make(chan struct{})
	counts := make(chan int, 4)
	go func() {
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:8090/api/objects/uid-sa/bindings", nil)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				var grants []Grant
				_ = json.Unmarshal(rec.Body.Bytes(), &grants)
				counts <- len(grants)
			})
		}
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock")
	}
	for range 4 {
		if n := <-counts; n != 50 {
			t.Errorf("got %d grants", n)
		}
	}
}

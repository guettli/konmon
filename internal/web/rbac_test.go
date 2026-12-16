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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// ServiceAccount and ClusterRole pages at once with konmon run's pool of two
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
		cr := store.ObjectRef{GVR: schema.GroupVersionResource{Group: rbacv1.GroupName, Version: "v1", Resource: "clusterroles"}, Kind: "ClusterRole", Name: "r", UID: "uid-r"}
		if _, err := tx.UpsertObject(cr, "1", "h", []byte(`{}`), false, t0); err != nil {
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
	counts := make(chan int, 8)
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
			wg.Go(func() {
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:8090/api/objects/uid-r/boundby", nil)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				var b boundBy
				_ = json.Unmarshal(rec.Body.Bytes(), &b)
				counts <- len(b.Bindings)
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
	for range 8 {
		if n := <-counts; n != 50 {
			t.Errorf("got %d grants", n)
		}
	}
}

func TestBoundBy(t *testing.T) {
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
		{rbac("clusterroles"), "ClusterRole", "", "view-extra", "uid-extra", `{"metadata":{"labels":{"rbac.example/aggregate-to-view":"true"}}}`},
		{rbac("clusterroles"), "ClusterRole", "", "view", "uid-view", `{"aggregationRule":{"clusterRoleSelectors":[{"matchLabels":{"rbac.example/aggregate-to-view":"true"}}]}}`},
		{rbac("clusterroles"), "ClusterRole", "", "admin", "uid-admin", `{"aggregationRule":{"clusterRoleSelectors":[{"matchLabels":{"rbac.example/aggregate-to-admin":"true"}}]}}`},
		{rbac("rolebindings"), "RoleBinding", "shop", "read", "uid-rb", `{"roleRef":{"kind":"Role","name":"reader"},"subjects":[{"kind":"ServiceAccount","name":"app"},{"kind":"User","name":"bob"}]}`},
		// A Role of the same name in another namespace: not this one.
		{rbac("rolebindings"), "RoleBinding", "other", "read", "uid-rb2", `{"roleRef":{"kind":"Role","name":"reader"},"subjects":[{"kind":"User","name":"eve"}]}`},
		// A RoleBinding to a ClusterRole of the same name: not the Role.
		{rbac("rolebindings"), "RoleBinding", "shop", "cluster-read", "uid-rb3", `{"roleRef":{"kind":"ClusterRole","name":"reader"},"subjects":[]}`},
		{rbac("rolebindings"), "RoleBinding", "shop", "extra", "uid-rb4", `{"roleRef":{"kind":"ClusterRole","name":"view-extra"},"subjects":[{"kind":"Group","name":"devs"}]}`},
		{rbac("clusterrolebindings"), "ClusterRoleBinding", "", "extra-all", "uid-crb", `{"roleRef":{"kind":"ClusterRole","name":"view-extra"},"subjects":[{"kind":"ServiceAccount","namespace":"shop","name":"app"},{"kind":"ServiceAccount","namespace":"shop","name":"gone"}]}`},
		// A RoleBinding in another namespace grants the ClusterRole there.
		{rbac("rolebindings"), "RoleBinding", "other", "extra", "uid-rb5", `{"roleRef":{"kind":"ClusterRole","name":"view-extra"},"subjects":[{"kind":"ServiceAccount","name":"app"}]}`},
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
	names := func(b boundBy) []string {
		got := make([]string, 0, len(b.Bindings)+len(b.AggregatedInto))
		for _, x := range b.Bindings {
			var subjects []string
			for _, s := range x.Subjects {
				subjects = append(subjects, s.Kind+":"+s.Namespace+"/"+s.Name+":"+s.UID)
			}
			got = append(got, x.Binding.Namespace+"/"+x.Binding.Name+" "+strings.Join(subjects, ","))
		}
		for _, r := range b.AggregatedInto {
			got = append(got, "into "+r.Name+":"+r.UID)
		}
		return got
	}
	var role boundBy
	get(t, h, "/api/objects/uid-role/boundby", &role)
	if got, want := names(role), []string{"shop/read ServiceAccount:shop/app:uid-sa,User:/bob:"}; !slices.Equal(got, want) {
		t.Errorf("role: %q", got)
	}
	var extra boundBy
	get(t, h, "/api/objects/uid-extra/boundby", &extra)
	want := []string{"other/extra ServiceAccount:other/app:", "shop/extra Group:/devs:", "/extra-all ServiceAccount:shop/app:uid-sa,ServiceAccount:shop/gone:", "into view:uid-view"}
	if got := names(extra); !slices.Equal(got, want) {
		t.Errorf("clusterrole: %q", got)
	}
	var none boundBy
	get(t, h, "/api/objects/uid-sa/boundby", &none)
	if len(none.Bindings) != 0 || len(none.AggregatedInto) != 0 {
		t.Errorf("sa: %+v", none)
	}
	// A deleted Role: the live bindings of its name are of a newer one.
	err = st.Update(ctx, func(tx *store.Tx) error {
		return tx.MarkDeleted("uid-role", t0.Add(time.Minute))
	})
	if err != nil {
		t.Fatal(err)
	}
	var deleted boundBy
	get(t, h, "/api/objects/uid-role/boundby", &deleted)
	if len(deleted.Bindings) != 0 {
		t.Errorf("deleted: %+v", deleted)
	}
}

func TestAggregates(t *testing.T) {
	rule := &rbacv1.AggregationRule{ClusterRoleSelectors: []metav1.LabelSelector{{MatchLabels: map[string]string{"a": "1"}}, {MatchLabels: map[string]string{"b": "1"}}}}
	if !aggregates(rule, map[string]string{"b": "1"}) || aggregates(rule, map[string]string{"c": "1"}) || aggregates(nil, map[string]string{"a": "1"}) {
		t.Error("selectors")
	}
	// An empty selector selects all, as the controller lists with it.
	if !aggregates(&rbacv1.AggregationRule{ClusterRoleSelectors: []metav1.LabelSelector{{}}}, nil) {
		t.Error("empty")
	}
	exprs := &rbacv1.AggregationRule{ClusterRoleSelectors: []metav1.LabelSelector{{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "tier", Operator: metav1.LabelSelectorOpIn, Values: []string{"a", "b"}}}}}}
	if !aggregates(exprs, map[string]string{"tier": "b"}) || aggregates(exprs, map[string]string{"tier": "c"}) {
		t.Error("expressions")
	}
}

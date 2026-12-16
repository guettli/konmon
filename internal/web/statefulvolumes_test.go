package web

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestClaimOf(t *testing.T) {
	for pvc, want := range map[string]int{
		"data-web-0": 0, "data-web-12": 12, "logs-web-3": 3, "data-web-": -1, "data-web-01": -1,
		"data-web--1": -1, "data-web-x-0": -1, "data-webby-0": -1, "other-web-0": -1,
	} {
		_, n, ok := claimOf(pvc, "web", []string{"data", "logs"})
		if !ok {
			n = -1
		}
		if n != want {
			t.Errorf("%s: got %d", pvc, n)
		}
	}
}

func TestStatefulSetVolumes(t *testing.T) {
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
		{gvr("apps", "statefulsets"), "StatefulSet", "shop", "web", "uid-sts", `{"spec":{"replicas":1,"volumeClaimTemplates":[{"metadata":{"name":"data"}}]}}`},
		{gvr("", "pods"), "Pod", "shop", "web-0", "uid-pod", `{}`},
		{gvr("", "persistentvolumeclaims"), "PersistentVolumeClaim", "shop", "data-web-0", "uid-0", `{"spec":{"resources":{"requests":{"storage":"1Gi"}}}}`},
		{gvr("", "persistentvolumeclaims"), "PersistentVolumeClaim", "shop", "data-web-1", "uid-1", `{"spec":{"resources":{"requests":{"storage":"1Gi"}}}}`},
		{gvr("", "persistentvolumeclaims"), "PersistentVolumeClaim", "shop", "data-web-x-0", "uid-x", `{}`},
		{gvr("", "persistentvolumeclaims"), "PersistentVolumeClaim", "other", "data-web-0", "uid-other", `{}`},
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
	h := (&Server{Store: st, Now: func() time.Time { return t0.Add(time.Hour) }}).Handler()
	summary := func() []string {
		var res statefulVolumes
		get(t, h, "/api/objects/uid-sts/volumes", &res)
		got := make([]string, 0, len(res.Volumes))
		for _, v := range res.Volumes {
			s := v.PVC + " " + v.Template
			if v.NoPod {
				s += " no Pod"
			}
			got = append(got, s)
		}
		return got
	}
	if got := summary(); !slices.Equal(got, []string{"data-web-0 data", "data-web-1 data no Pod"}) {
		t.Errorf("got %q", got)
	}
	// Deleted: no Pod is its.
	if err := st.Update(ctx, func(tx *store.Tx) error { return tx.MarkDeleted("uid-sts", t0.Add(time.Minute)) }); err != nil {
		t.Fatal(err)
	}
	if got := summary(); !slices.Equal(got, []string{"data-web-0 data no Pod", "data-web-1 data no Pod"}) {
		t.Errorf("deleted: %q", got)
	}
	var none statefulVolumes
	get(t, h, "/api/objects/uid-pod/volumes", &none)
	if len(none.Volumes) != 0 {
		t.Errorf("a Pod: %+v", none)
	}
}

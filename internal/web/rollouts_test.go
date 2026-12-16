package web

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestRollouts(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rsGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		dep := store.ObjectRef{GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-web"}
		if _, err := tx.UpsertObject(dep, "1", "h", []byte(`{"metadata":{"name":"web"}}`), false, t0); err != nil {
			return err
		}
		for i, image := range []string{"app:v1", "app:v2", "app:v3"} {
			n := strconv.Itoa(i + 1)
			replicas := "0"
			if i == 2 {
				replicas = "2"
			}
			rs := `{"metadata":{"name":"web-` + n + `","annotations":{"deployment.kubernetes.io/revision":"` + n + `"},
				"ownerReferences":[{"kind":"Deployment","name":"web","uid":"uid-web","controller":true}]},
				"spec":{"replicas":` + replicas + `,"template":{"metadata":{"labels":{"app":"web","pod-template-hash":"h` + n + `"}},
				"spec":{"containers":[{"name":"app","image":"` + image + `"}]}}},"status":{"readyReplicas":` + replicas + `}}`
			ref := store.ObjectRef{GVR: rsGVR, Kind: "ReplicaSet", Namespace: "shop", Name: "web-" + n, UID: "uid-rs" + n}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(rs), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	var revs []RolloutRevision
	get(t, h, "/api/objects/uid-web/rollouts", &revs)
	if len(revs) != 3 || revs[0].Revision != 3 || revs[0].Replicas != 2 || revs[2].Diff != "" ||
		!strings.Contains(revs[0].Diff, "-  - image: app:v2\n+  - image: app:v3") || strings.Contains(revs[0].Diff, "pod-template-hash") {
		t.Errorf("got %+v", revs)
	}
	// A deleted ReplicaSet and one without revision: listed, not diffed.
	err = st.Update(ctx, func(tx *store.Tx) error {
		if err := tx.MarkDeleted("uid-rs1", t0.Add(time.Hour)); err != nil {
			return err
		}
		ref := store.ObjectRef{GVR: rsGVR, Kind: "ReplicaSet", Namespace: "shop", Name: "web-x", UID: "uid-rsx"}
		_, err := tx.UpsertObject(ref, "1", "h", []byte(`{"metadata":{"name":"web-x","ownerReferences":[{"kind":"Deployment","name":"web","uid":"uid-web","controller":true}]},
			"spec":{"template":{"spec":{"initContainers":[{"name":"i","image":"busybox"}],"containers":[{"name":"app","image":"app:x"}]}}}}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	get(t, h, "/api/objects/uid-web/rollouts", &revs)
	if len(revs) != 4 || revs[2].DeletedAt.IsZero() || revs[3].Revision != 0 || revs[3].Diff != "" || revs[2].Diff != "" ||
		!slices.Equal(revs[3].Images, []string{"init: busybox", "app:x"}) {
		t.Errorf("deleted and unknown: %+v", revs)
	}
	get(t, h, "/api/objects/uid-rs1/rollouts", &revs)
	if len(revs) != 0 {
		t.Errorf("not a deployment: %+v", revs)
	}
}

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

func TestDrainPods(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctrl := func(kind string) string {
		return `"ownerReferences":[{"kind":"` + kind + `","name":"x","controller":true}]`
	}
	pods := map[string]string{
		"web":    `{"metadata":{` + ctrl("ReplicaSet") + `},"spec":{"nodeName":"n1"}}`,
		"cache":  `{"metadata":{` + ctrl("ReplicaSet") + `},"spec":{"nodeName":"n1","volumes":[{"name":"tmp","emptyDir":{}}]}}`,
		"bare":   `{"metadata":{},"spec":{"nodeName":"n1","volumes":[{"name":"scratch","emptyDir":{}}]}}`,
		"agent":  `{"metadata":{` + ctrl("DaemonSet") + `},"spec":{"nodeName":"n1","volumes":[{"name":"tmp","emptyDir":{}}]}}`,
		"static": `{"metadata":{"annotations":{"kubernetes.io/config.mirror":"abc"},` + ctrl("Node") + `},"spec":{"nodeName":"n1"}}`,
		"done":   `{"metadata":{},"spec":{"nodeName":"n1","volumes":[{"name":"tmp","emptyDir":{}}]},"status":{"phase":"Succeeded"}}`,
		"dsdone": `{"metadata":{` + ctrl("DaemonSet") + `},"spec":{"nodeName":"n1"},"status":{"phase":"Failed"}}`,
		"orphan": `{"metadata":{"ownerReferences":[{"kind":"DaemonSet","name":"gone","controller":true}]},"spec":{"nodeName":"n1"}}`,
		"ending": `{"metadata":{"deletionTimestamp":"2026-01-01T00:00:00Z",` + ctrl("ReplicaSet") + `},"spec":{"nodeName":"n1"}}`,
		"other":  `{"metadata":{},"spec":{"nodeName":"n10"}}`,
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for name, body := range pods {
			ref := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "pods"}, Kind: "Pod", Namespace: "shop", Name: name, UID: "uid-" + name}
			if _, err := tx.UpsertObject(ref, "1", name, []byte(body), false, t0); err != nil {
				return err
			}
		}
		ds := store.ObjectRef{GVR: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, Kind: "DaemonSet", Namespace: "shop", Name: "x", UID: "uid-ds"}
		_, err := tx.UpsertObject(ds, "1", "ds", []byte(`{}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []DrainPod
	get(t, (&Server{Store: st}).Handler(), "/api/nodes/n1/drain", &got)
	lines := make([]string, 0, len(got))
	for _, p := range got {
		line := p.Name + " " + p.Action + " " + strings.Join(p.Flags, ",") + " " + strings.Join(p.EmptyDir, ",")
		if p.Terminating {
			line += " terminating"
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	want := []string{
		"agent skip --ignore-daemonsets ",
		"bare unmanaged --force,--delete-emptydir-data scratch",
		"cache evict --delete-emptydir-data tmp",
		"done delete  ",
		"dsdone delete  ",
		"ending evict   terminating",
		"orphan unmanaged --force ",
		"static skip  ",
		"web evict  ",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("got\n%s", strings.Join(lines, "\n"))
	}
}

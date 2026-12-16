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
		"done":   `{"metadata":{},"spec":{"nodeName":"n1"},"status":{"phase":"Succeeded"}}`,
		"other":  `{"metadata":{},"spec":{"nodeName":"n10"}}`,
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for name, body := range pods {
			ref := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "pods"}, Kind: "Pod", Namespace: "shop", Name: name, UID: "uid-" + name}
			if _, err := tx.UpsertObject(ref, "1", name, []byte(body), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []DrainPod
	get(t, (&Server{Store: st}).Handler(), "/api/nodes/n1/drain", &got)
	lines := make([]string, 0, len(got))
	for _, p := range got {
		lines = append(lines, p.Name+" "+p.Action+" "+strings.Join(p.Flags, ",")+" "+strings.Join(p.EmptyDir, ","))
	}
	slices.Sort(lines)
	want := []string{
		"agent skip --ignore-daemonsets ",
		"bare lose --force,--delete-emptydir-data scratch",
		"cache evict --delete-emptydir-data tmp",
		"done ignore  ",
		"static skip  ",
		"web evict  ",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("got\n%s", strings.Join(lines, "\n"))
	}
}

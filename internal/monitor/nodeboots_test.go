package monitor

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

func nodeItem(name, uid, bootID string) checks.Item {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Node",
		"status": map[string]any{"nodeInfo": map[string]any{"bootID": bootID}},
	}}
	obj.SetName(name)
	obj.SetUID(types.UID(uid))
	return checks.Item{GVR: schema.GroupVersionResource{Version: "v1", Resource: "nodes"}, Obj: obj}
}

func TestNodeReboots(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := &Monitor{cfg: Config{Log: slog.New(slog.DiscardHandler)}, store: st}
	t0 := time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)

	// First seen: no reboot. A virtual kubelet without boot ID is left out.
	r, err := m.nodeReboots(ctx, t0, []checks.Item{nodeItem("n1", "u1", "a"), nodeItem("vk", "u9", "")})
	if err != nil || len(r["n1"]) != 0 || r["vk"] != nil {
		t.Fatalf("first: %v %v", r, err)
	}
	// The same boot later: still none. Then a new boot: a reboot.
	if r, err = m.nodeReboots(ctx, t0.Add(time.Minute), []checks.Item{nodeItem("n1", "u1", "a")}); err != nil || len(r["n1"]) != 0 {
		t.Fatalf("same boot: %v %v", r, err)
	}
	t1 := t0.Add(time.Hour)
	if r, err = m.nodeReboots(ctx, t1, []checks.Item{nodeItem("n1", "u1", "b")}); err != nil || len(r["n1"]) != 1 || !r["n1"][0].Equal(t1) {
		t.Fatalf("reboot: %v %v", r, err)
	}
	// Recorded: a new konmon (restart) knows the reboot.
	m2 := &Monitor{cfg: m.cfg, store: st}
	if r, err = m2.nodeReboots(ctx, t1.Add(time.Hour), []checks.Item{nodeItem("n1", "u1", "b")}); err != nil || len(r["n1"]) != 1 {
		t.Fatalf("after restart: %v %v", r, err)
	}
	// The first boot pruned, konmon restarted: still a reboot.
	if err := st.Update(ctx, func(tx *store.Tx) error {
		_, err := tx.Prune(t0.Add(30 * time.Minute))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	m3 := &Monitor{cfg: m.cfg, store: st}
	if r, err = m3.nodeReboots(ctx, t1.Add(time.Hour), []checks.Item{nodeItem("n1", "u1", "b")}); err != nil || len(r["n1"]) != 1 {
		t.Fatalf("after prune and restart: %v %v", r, err)
	}
	// A new Node of the same name (another uid) starts anew.
	if r, err = m2.nodeReboots(ctx, t1.Add(2*time.Hour), []checks.Item{nodeItem("n1", "u2", "c")}); err != nil || len(r["n1"]) != 0 {
		t.Fatalf("replaced Node: %v %v", r, err)
	}
}

func TestNodeRebootsWriteFails(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	m := &Monitor{cfg: Config{Log: slog.New(slog.DiscardHandler)}, store: st}
	t0 := time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)
	if _, err := m.nodeReboots(ctx, t0, []checks.Item{nodeItem("n1", "u1", "a")}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close() // writes fail now
	r, err := m.nodeReboots(ctx, t0.Add(time.Hour), []checks.Item{nodeItem("n1", "u1", "b")})
	if err != nil || len(r["n1"]) != 1 {
		t.Fatalf("a reboot which could not be written counts anyway: %v %v", r, err)
	}
	if len(m.boots["u1"]) != 1 {
		t.Fatalf("not cached, so it is written next time: %v", m.boots["u1"])
	}
}

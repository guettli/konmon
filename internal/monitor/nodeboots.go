package monitor

import (
	"context"
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

// bootOf returns the uid, name and boot ID of a Node item; ok is false for
// other types and Nodes without boot ID (virtual kubelets).
func bootOf(it checks.Item) (b store.NodeBoot, ok bool) {
	if it.GVR.Group != "" || it.GVR.Resource != "nodes" {
		return b, false
	}
	bootID, _, _ := unstructured.NestedString(it.Obj.Object, "status", "nodeInfo", "bootID")
	b = store.NodeBoot{NodeUID: string(it.Obj.GetUID()), Node: it.Obj.GetName(), BootID: bootID}
	return b, b.BootID != "" && b.NodeUID != ""
}

// NodeReboots returns the reboots of the Nodes in items, by name: when a
// boot ID after the first was seen. A Node replaced by one of the same
// name (another uid) starts anew.
func NodeReboots(boots map[string][]store.NodeBoot, items []checks.Item) map[string][]time.Time {
	result := map[string][]time.Time{}
	for _, it := range items {
		b, ok := bootOf(it)
		if !ok {
			continue
		}
		seen := boots[b.NodeUID]
		times := []time.Time{}
		for i := 1; i < len(seen); i++ {
			times = append(times, seen[i].FirstSeen)
		}
		result[b.Node] = times
	}
	return result
}

// nodeReboots records new boot IDs of the Nodes in items (seen at now) and
// returns the reboots, see NodeReboots.
func (m *Monitor) nodeReboots(ctx context.Context, now time.Time, items []checks.Item) (map[string][]time.Time, error) {
	if m.boots == nil {
		boots, err := m.store.NodeBoots(ctx)
		if err != nil {
			return nil, err
		}
		m.boots = boots
	}
	var added []store.NodeBoot
	for _, it := range items {
		b, ok := bootOf(it)
		if !ok || slices.ContainsFunc(m.boots[b.NodeUID], func(x store.NodeBoot) bool { return x.BootID == b.BootID }) {
			continue
		}
		b.FirstSeen = now
		added = append(added, b)
	}
	if len(added) > 0 {
		if err := m.store.Update(ctx, func(tx *store.Tx) error { return tx.AddNodeBoots(now, added) }); err != nil {
			return nil, err
		}
		for _, b := range added {
			m.boots[b.NodeUID] = append(m.boots[b.NodeUID], b)
		}
	}
	return NodeReboots(m.boots, items), nil
}

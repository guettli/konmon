package web

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/usage"
)

// NodeRow is a Node of the nodes page.
type NodeRow struct {
	UID   string   `json:"uid"`
	Name  string   `json:"name"`
	Roles []string `json:"roles"`
	// Ready: the status of the Ready condition (True, False, Unknown).
	Ready string `json:"ready"`
	// Problems: other conditions which are not healthy, e.g.
	// MemoryPressure.
	Problems      []string `json:"problems"`
	Unschedulable bool     `json:"unschedulable,omitempty"`
	Taints        []string `json:"taints"`
	Kubelet       string   `json:"kubelet,omitempty"`
	NodeSummary
	LastReboot time.Time `json:"lastReboot,omitzero"`
	CreatedAt  time.Time `json:"createdAt,omitzero"`
}

var nodeResource = schema.GroupResource{Resource: "nodes"}

// nodes serves all stored Nodes with the requests of their Pods.
func (s *Server) nodes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	byName := map[string]*NodeRow{}
	var rows []*NodeRow
	err := s.Store.LiveObjectsOf(ctx, nodeResource, func(row store.ObjectRow, data []byte) error {
		var n corev1.Node
		_ = json.Unmarshal(data, &n) // not decodable: listed by name
		nr := &NodeRow{
			UID: row.UID, Name: row.Name, Roles: []string{}, Problems: []string{}, Taints: []string{}, Ready: "Unknown",
			Unschedulable: n.Spec.Unschedulable, Kubelet: n.Status.NodeInfo.KubeletVersion, CreatedAt: n.CreationTimestamp.Time,
			NodeSummary: NodeSummary{Reboots: []time.Time{}},
		}
		for k := range n.Labels {
			if role, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && role != "" {
				nr.Roles = append(nr.Roles, role)
			}
		}
		slices.Sort(nr.Roles)
		for _, c := range n.Status.Conditions {
			switch {
			case c.Type == corev1.NodeReady:
				nr.Ready = string(c.Status)
			case c.Status == corev1.ConditionTrue:
				// The other conditions of the kubelet are healthy when False.
				nr.Problems = append(nr.Problems, string(c.Type))
			}
		}
		for _, t := range n.Spec.Taints {
			nr.Taints = append(nr.Taints, t.Key+":"+string(t.Effect))
		}
		if q, ok := n.Status.Allocatable[corev1.ResourceCPU]; ok {
			nr.AllocatableCPU = q.AsApproximateFloat64()
		}
		if q, ok := n.Status.Allocatable[corev1.ResourceMemory]; ok {
			nr.AllocatableMemory = q.AsApproximateFloat64()
		}
		if q, ok := n.Status.Allocatable[corev1.ResourcePods]; ok {
			nr.AllocatablePods = q.Value()
		}
		byName[row.Name] = nr
		rows = append(rows, nr)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	err = s.Store.LiveObjectsOf(ctx, podResource, func(_ store.ObjectRow, data []byte) error {
		var p corev1.Pod
		if err := json.Unmarshal(data, &p); err != nil {
			return nil //nolint:nilerr // not decodable: not counted
		}
		nr := byName[p.Spec.NodeName]
		if nr == nil || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			return nil
		}
		cpu, mem := usage.PodRequests(&p.Spec)
		nr.RequestedCPU += cpu
		nr.RequestedMemory += mem
		nr.Pods++
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	boots, err := s.Store.NodeBoots(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, nr := range rows {
		for _, b := range boots[nr.UID] {
			if b.Reboot {
				nr.Reboots = append(nr.Reboots, b.FirstSeen)
				if b.FirstSeen.After(nr.LastReboot) {
					nr.LastReboot = b.FirstSeen
				}
			}
		}
	}
	slices.SortFunc(rows, func(a, b *NodeRow) int { return cmp.Compare(a.Name, b.Name) })
	result := make([]NodeRow, 0, len(rows))
	for _, nr := range rows {
		result = append(result, *nr)
	}
	s.writeJSON(w, result)
}

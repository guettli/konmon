package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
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
	result, err := s.nodeRows(r.Context(), nil)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, result)
}

// nodeRows returns all stored Nodes with the requests of their Pods: of
// pods if not nil (already read), else of the stored Pods.
func (s *Server) nodeRows(ctx context.Context, pods []Pod) ([]NodeRow, error) {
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
		// The label of older installers (kops).
		if role := n.Labels["kubernetes.io/role"]; role != "" && !slices.Contains(nr.Roles, role) {
			nr.Roles = append(nr.Roles, role)
		}
		slices.Sort(nr.Roles)
		for _, c := range n.Status.Conditions {
			switch {
			case c.Type == corev1.NodeReady:
				nr.Ready = string(c.Status)
			case c.Status == corev1.ConditionTrue && badWhenTrue(string(c.Type)):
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
		return nil, err
	}
	if pods != nil {
		for _, p := range pods {
			if nr := byName[p.Node]; nr != nil && p.Scheduled {
				nr.RequestedCPU += p.CPURequest
				nr.RequestedMemory += p.MemoryRequest
				nr.Pods++
			}
		}
	} else {
		err = s.Store.LiveObjectsOf(ctx, podResource, func(_ store.ObjectRow, data []byte) error {
			if !bytes.Contains(data, []byte(`"nodeName":`)) {
				return nil // not scheduled
			}
			// Only what is needed: not the status of the containers and the
			// managedFields.
			var p struct {
				Spec   corev1.PodSpec
				Status struct{ Phase corev1.PodPhase }
			}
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
			return nil, err
		}
	}
	boots, err := s.Store.NodeBoots(ctx)
	if err != nil {
		return nil, err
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
	return result, nil
}

// badWhenTrue reports whether a Node condition other than Ready means a
// problem when it is True: those of the kubelet (MemoryPressure,
// DiskPressure, PIDPressure, NetworkUnavailable) and those which name a
// problem, like KernelDeadlock or FrequentKubeletRestart of the
// node-problem-detector. Other conditions (of clouds, like EtcdIsVoter)
// are left out: their polarity is not known.
func badWhenTrue(t string) bool {
	return problemCondition.MatchString(t)
}

var problemCondition = regexp.MustCompile(`Pressure|Unavailable|Deadlock|ReadonlyFilesystem|Corrupt|Problem|Unhealthy|Frequent|Fail|Error|Broken|NotReady|Down`)

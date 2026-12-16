package web

import (
	"bytes"
	"encoding/json"
	"net/http"

	corev1 "k8s.io/api/core/v1"

	"github.com/guettli/konmon/internal/store"
)

// DrainPod is a Pod on a Node and what `kubectl drain` does with it.
type DrainPod struct {
	Object
	Owner string `json:"owner,omitempty"`
	// Action: "evict" (the default), "skip" (mirror Pods, DaemonSet Pods
	// with --ignore-daemonsets), "ignore" (finished), "lose" (no
	// controller: deleted with --force, not recreated).
	Action string `json:"action"`
	// Flags kubectl drain needs for it: --ignore-daemonsets,
	// --delete-emptydir-data (its emptyDir data is lost), --force.
	Flags []string `json:"flags,omitempty"`
	// EmptyDir: its emptyDir volumes, whose data is lost.
	EmptyDir []string `json:"emptyDir,omitempty"`
}

// drainPods serves the Pods on a Node with what `kubectl drain` does with
// each; the PodDisruptionBudgets which block it are findings of
// pdb-blocks-drain, where its Pods could go is node-loss-capacity.
func (s *Server) drainPods(w http.ResponseWriter, r *http.Request) {
	node := r.PathValue("name")
	needle := []byte(`"nodeName":"` + node + `"`)
	result := []DrainPod{}
	err := s.Store.LiveObjectsOf(r.Context(), podResource, func(row store.ObjectRow, data []byte) error {
		if !bytes.Contains(data, needle) {
			return nil
		}
		// Not decodable: no nodeName, not listed.
		var p corev1.Pod
		_ = json.Unmarshal(data, &p)
		if p.Spec.NodeName != node {
			return nil
		}
		result = append(result, drainAction(toObject(&row), &p))
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, result)
}

// drainAction: what kubectl drain does with a Pod (the filters of
// k8s.io/kubectl/pkg/drain, in their order).
func drainAction(o Object, p *corev1.Pod) DrainPod {
	d := DrainPod{Object: o, Action: "evict"}
	var controller *string
	for _, ref := range p.OwnerReferences {
		if ref.Controller != nil && *ref.Controller {
			owner := ref.Kind + "/" + ref.Name
			d.Owner, controller = owner, &ref.Kind
		}
	}
	_, mirror := p.Annotations[corev1.MirrorPodAnnotationKey]
	switch {
	case controller != nil && *controller == "DaemonSet":
		d.Action, d.Flags = "skip", []string{"--ignore-daemonsets"}
		return d
	case mirror:
		d.Action = "skip" // a static Pod: the kubelet owns it
		return d
	case p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed:
		d.Action = "ignore" // deleted, nothing is lost
		return d
	}
	if controller == nil {
		d.Action, d.Flags = "lose", []string{"--force"}
	}
	for _, v := range p.Spec.Volumes {
		if v.EmptyDir != nil {
			d.EmptyDir = append(d.EmptyDir, v.Name)
		}
	}
	if len(d.EmptyDir) > 0 {
		d.Flags = append(d.Flags, "--delete-emptydir-data")
	}
	return d
}

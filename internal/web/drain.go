package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

// DrainPod is a Pod on a Node and what `kubectl drain` does with it.
type DrainPod struct {
	Object
	Owner string `json:"owner,omitempty"`
	// Action: "evict" (the default), "skip" (mirror Pods, DaemonSet Pods
	// with --ignore-daemonsets), "delete" (finished: nothing is lost),
	// "unmanaged" (no controller, or its DaemonSet is gone: evicted only
	// with --force, nothing recreates it).
	Action string `json:"action"`
	// Flags kubectl drain needs for it: --ignore-daemonsets,
	// --delete-emptydir-data (its emptyDir data is lost), --force.
	Flags []string `json:"flags,omitempty"`
	// EmptyDir: its emptyDir volumes, whose data is lost.
	EmptyDir []string `json:"emptyDir,omitempty"`
	// Terminating: being deleted already; drain evicts it again and waits.
	Terminating bool `json:"terminating,omitempty"`
}

// drainPods serves the Pods on a Node with what `kubectl drain` does with
// each; the PodDisruptionBudgets which block it are findings of
// pdb-blocks-drain, where its Pods could go is node-loss-capacity.
func (s *Server) drainPods(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	node := r.PathValue("name")
	needle := []byte(`"nodeName":"` + node + `"`)
	result := []DrainPod{}
	err := s.Store.LiveObjectsOf(ctx, podResource, func(row store.ObjectRow, data []byte) error {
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
	// A DaemonSet Pod whose DaemonSet is gone: kubectl needs --force (after
	// the scan: no query inside one).
	daemonSets := &uidCache{s: s, uids: map[string]string{}}
	for i := range result {
		d := &result[i]
		name, ok := strings.CutPrefix(d.Owner, "DaemonSet/")
		if !ok || d.Action != "skip" {
			continue
		}
		uid, err := daemonSets.uid(ctx, schema.GroupResource{Group: "apps", Resource: "daemonsets"}, d.Namespace, name)
		if err != nil {
			s.fail(w, err)
			return
		}
		if uid == "" {
			d.Action, d.Flags = "unmanaged", []string{"--force"}
		}
	}
	s.writeJSON(w, result)
}

// drainAction: what kubectl drain does with a Pod (the filters of
// k8s.io/kubectl/pkg/drain: finished Pods are deleted by all of them,
// then DaemonSet, mirror, emptyDir and unreplicated Pods).
func drainAction(o Object, p *corev1.Pod) DrainPod {
	d := DrainPod{Object: o, Action: "evict", Terminating: p.DeletionTimestamp != nil}
	controller := ""
	for _, ref := range p.OwnerReferences {
		// The first controller, like metav1.GetControllerOf.
		if ref.Controller != nil && *ref.Controller {
			d.Owner, controller = ref.Kind+"/"+ref.Name, ref.Kind
			break
		}
	}
	_, mirror := p.Annotations[corev1.MirrorPodAnnotationKey]
	switch {
	case p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed:
		d.Action = "delete"
		return d
	case controller == "DaemonSet":
		d.Action, d.Flags = "skip", []string{"--ignore-daemonsets"}
		return d
	case mirror:
		d.Action = "skip" // a static Pod: the kubelet owns it
		return d
	}
	if controller == "" {
		d.Action, d.Flags = "unmanaged", []string{"--force"}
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

// uidCache looks up stored objects by group, resource, namespace and
// name once per request.
type uidCache struct {
	s    *Server
	uids map[string]string
}

func (c *uidCache) uid(ctx context.Context, gr schema.GroupResource, namespace, name string) (string, error) {
	key := gr.String() + "/" + namespace + "/" + name
	if uid, ok := c.uids[key]; ok {
		return uid, nil
	}
	row, _, err := c.s.Store.LiveObject(ctx, gr, namespace, name)
	if err != nil {
		return "", err
	}
	uid := ""
	if row != nil {
		uid = row.UID
	}
	c.uids[key] = uid
	return uid, nil
}

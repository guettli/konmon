package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

var (
	serviceResource = schema.GroupResource{Resource: "services"}
	pdbGroupRes     = schema.GroupResource{Group: "policy", Resource: "poddisruptionbudgets"}
	netpolGroupRes  = schema.GroupResource{Group: "networking.k8s.io", Resource: "networkpolicies"}
	hpaGroupRes     = schema.GroupResource{Group: "autoscaling", Resource: "horizontalpodautoscalers"}
)

type selectedBy struct {
	// Supported: a Pod or a workload with a pod template.
	Supported bool   `json:"supported"`
	Users     []User `json:"users"`
	// TemplateLabels: the labels matched are those of the pod template:
	// labels its controller adds to the Pods (pod-template-hash) are not.
	TemplateLabels bool `json:"templateLabels,omitempty"`
	// NoPDB: a Deployment or StatefulSet with 2 or more replicas (the
	// minReplicas of its autoscaler) which no PDB covers, as the check
	// workload-pdb-missing judges: a drain may evict all its Pods.
	NoPDB int32 `json:"noPdb,omitempty"`
	// PDBs: how many PodDisruptionBudgets select its Pods; more than one
	// makes evictions fail (pod-multiple-pdbs).
	PDBs int `json:"pdbs"`
	// Done: a finished or terminating Pod: nothing selects it any more.
	Done bool `json:"done,omitempty"`
}

// podLabels: the labels of a Pod, or of the pod template of a workload;
// ok false for other objects.
func podLabels(gr schema.GroupResource, data []byte) (labels.Set, bool, error) {
	var obj struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Spec struct {
			Template struct {
				Metadata struct {
					Labels map[string]string `json:"labels"`
				} `json:"metadata"`
			} `json:"template"`
			JobTemplate struct {
				Spec struct {
					Template struct {
						Metadata struct {
							Labels map[string]string `json:"labels"`
						} `json:"metadata"`
					} `json:"template"`
				} `json:"spec"`
			} `json:"jobTemplate"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, false, err
	}
	switch gr {
	case podResource:
		return obj.Metadata.Labels, true, nil
	case schema.GroupResource{Group: "batch", Resource: "cronjobs"}:
		return obj.Spec.JobTemplate.Spec.Template.Metadata.Labels, true, nil
	}
	for _, tr := range podTemplateResources {
		if tr.gr == gr {
			return obj.Spec.Template.Metadata.Labels, true, nil
		}
	}
	return nil, false, nil
}

// selectedByHandler serves what selects the Pods of a workload or a Pod:
// the Services, PodDisruptionBudgets and NetworkPolicies of its namespace
// whose selector matches their labels, and the HorizontalPodAutoscalers
// which scale it. The scans only decode: no query runs inside one.
func (s *Server) selectedByHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	self, data, err := s.Store.ObjectByUID(ctx, r.PathValue("uid"))
	if err != nil {
		s.fail(w, err)
		return
	}
	res := selectedBy{Users: []User{}}
	gr := schema.GroupResource{Group: self.GVR.Group, Resource: self.GVR.Resource}
	set, ok, err := podLabels(gr, data)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !ok || !self.DeletedAt.IsZero() {
		s.writeJSON(w, res)
		return
	}
	// A Rollout with workloadRef runs the pod template of a Deployment.
	if gr == rolloutResource && len(set) == 0 {
		if set, err = s.rolloutTemplateLabels(ctx, self.Namespace, data); err != nil {
			s.fail(w, err)
			return
		}
	}
	// A ReplicaSet's template has the labels of its Pods
	// (pod-template-hash too).
	res.Supported = true
	res.TemplateLabels = gr != podResource && gr != schema.GroupResource{Group: "apps", Resource: "replicasets"}
	res.Done = gr == podResource && podDone(data)
	add := func(row store.ObjectRow, how string) {
		res.Users = append(res.Users, User{Object: toObject(&row), How: []string{how}})
	}
	scans := []struct {
		gr    schema.GroupResource
		match func(data []byte) string
	}{
		{serviceResource, func(data []byte) string {
			var svc corev1.Service
			_ = json.Unmarshal(data, &svc)
			// No selector: none (its endpoints are managed by hand).
			if len(svc.Spec.Selector) == 0 || svc.Spec.Type == corev1.ServiceTypeExternalName {
				return ""
			}
			sel := labels.SelectorFromSet(svc.Spec.Selector)
			if !sel.Matches(set) {
				return ""
			}
			return "selector " + sel.String()
		}},
		{pdbGroupRes, func(data []byte) string {
			var pdb policyv1.PodDisruptionBudget
			_ = json.Unmarshal(data, &pdb)
			return selectorMatch(pdb.Spec.Selector, set)
		}},
		{netpolGroupRes, func(data []byte) string {
			var np networkingv1.NetworkPolicy
			_ = json.Unmarshal(data, &np)
			return selectorMatch(&np.Spec.PodSelector, set)
		}},
	}
	for _, sc := range scans {
		err := s.Store.LiveObjectsIn(ctx, sc.gr, self.Namespace, func(row store.ObjectRow, data []byte) error {
			if how := sc.match(data); how != "" {
				add(row, how)
			}
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	// The replicas a PDB is worth it for: spec.replicas, or the
	// minReplicas of the autoscaler.
	var spec struct {
		Spec struct {
			Replicas *int32 `json:"replicas"`
		} `json:"spec"`
	}
	_ = json.Unmarshal(data, &spec)
	replicas := int32(1)
	if spec.Spec.Replicas != nil {
		replicas = *spec.Spec.Replicas
	}
	if gr != podResource {
		err := s.Store.LiveObjectsIn(ctx, hpaGroupRes, self.Namespace, func(row store.ObjectRow, data []byte) error {
			var hpa struct {
				Spec struct {
					ScaleTargetRef struct {
						APIVersion string `json:"apiVersion"`
						Kind       string `json:"kind"`
						Name       string `json:"name"`
					} `json:"scaleTargetRef"`
					MinReplicas *int32 `json:"minReplicas"`
					MaxReplicas int32  `json:"maxReplicas"`
				} `json:"spec"`
			}
			_ = json.Unmarshal(data, &hpa)
			ref := hpa.Spec.ScaleTargetRef
			group, _, _ := strings.Cut(ref.APIVersion, "/")
			if !strings.Contains(ref.APIVersion, "/") {
				group = "" // "v1": the core group
			}
			if ref.Kind != self.Kind || ref.Name != self.Name || group != self.GVR.Group {
				return nil
			}
			lowest := int32(1)
			if hpa.Spec.MinReplicas != nil {
				lowest = *hpa.Spec.MinReplicas
			}
			replicas = lowest
			add(row, fmt.Sprintf("scales it (%d to %d replicas)", lowest, hpa.Spec.MaxReplicas))
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	for _, u := range res.Users {
		if u.Kind == "PodDisruptionBudget" {
			res.PDBs++
		}
	}
	workload := gr == schema.GroupResource{Group: "apps", Resource: "deployments"} || gr == schema.GroupResource{Group: "apps", Resource: "statefulsets"}
	if workload && res.PDBs == 0 && replicas >= 2 {
		res.NoPDB = replicas
	}
	// By kind, then name.
	slices.SortStableFunc(res.Users, func(a, b User) int {
		return strings.Compare(a.Kind+"/"+a.Name, b.Kind+"/"+b.Name)
	})
	s.writeJSON(w, res)
}

// selectorMatch: "selector …" (or "all Pods of the namespace") when a
// LabelSelector selects the labels; "" when not (nil selects none).
func selectorMatch(ls *metav1.LabelSelector, set labels.Set) string {
	if ls == nil {
		return ""
	}
	sel, err := metav1.LabelSelectorAsSelector(ls)
	if err != nil || !sel.Matches(set) {
		return ""
	}
	if sel.Empty() {
		return "all Pods of the namespace"
	}
	return "selector " + sel.String()
}

var rolloutResource = schema.GroupResource{Group: "argoproj.io", Resource: "rollouts"}

// rolloutTemplateLabels: the pod template labels of the Deployment an
// Argo Rollout references by spec.workloadRef; none without one.
func (s *Server) rolloutTemplateLabels(ctx context.Context, namespace string, data []byte) (labels.Set, error) {
	var ro struct {
		Spec struct {
			WorkloadRef *struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"workloadRef"`
		} `json:"spec"`
	}
	_ = json.Unmarshal(data, &ro)
	ref := ro.Spec.WorkloadRef
	if ref == nil || ref.Kind != "Deployment" {
		return nil, nil
	}
	gr := schema.GroupResource{Group: "apps", Resource: "deployments"}
	_, dep, err := s.Store.LiveObject(ctx, gr, namespace, ref.Name)
	if err != nil || dep == nil {
		return nil, err
	}
	set, _, err := podLabels(gr, dep)
	return set, err
}

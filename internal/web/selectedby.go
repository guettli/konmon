package web

import (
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
	switch {
	case gr == podResource:
		return obj.Metadata.Labels, true, nil
	case gr == schema.GroupResource{Group: "batch", Resource: "cronjobs"}:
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
	set, ok, _ := podLabels(gr, data)
	if !ok || !self.DeletedAt.IsZero() {
		s.writeJSON(w, res)
		return
	}
	res.Supported, res.TemplateLabels = true, gr != podResource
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
			add(row, fmt.Sprintf("scales it (%d to %d replicas)", lowest, hpa.Spec.MaxReplicas))
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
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

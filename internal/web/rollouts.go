package web

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
)

// RolloutRevision is a ReplicaSet of a Deployment: one revision of its
// pod template.
type RolloutRevision struct {
	Object
	// Revision: the deployment.kubernetes.io/revision annotation.
	Revision int64 `json:"revision"`
	// Replicas wanted and ready now.
	Replicas      int32     `json:"replicas"`
	ReadyReplicas int32     `json:"readyReplicas"`
	CreatedAt     time.Time `json:"createdAt,omitzero"`
	Images        []string  `json:"images"`
	// Diff of the pod template from the revision before; "" for the
	// first one known.
	Diff string `json:"diff,omitempty"`
}

// rollouts serves the revisions of a Deployment: its ReplicaSets, the
// newest first, each with the diff of its pod template to the one before.
func (s *Server) rollouts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := r.PathValue("uid")
	dep, _, err := s.Store.ObjectByUID(ctx, uid)
	if err != nil {
		s.fail(w, err)
		return
	}
	result := []RolloutRevision{}
	if dep.GVR.Group != "apps" || dep.GVR.Resource != "deployments" {
		s.writeJSON(w, result)
		return
	}
	owned, err := s.Store.OwnedBy(ctx, uid, dep.Namespace, maxOwned)
	if err != nil {
		s.fail(w, err)
		return
	}
	type rev struct {
		RolloutRevision
		template []byte
	}
	var revs []rev
	for i := range owned {
		if owned[i].GVR.Resource != "replicasets" {
			continue
		}
		_, data, err := s.Store.ObjectByUID(ctx, owned[i].UID)
		if err != nil {
			s.fail(w, err)
			return
		}
		var rs appsv1.ReplicaSet
		if err := json.Unmarshal(data, &rs); err != nil {
			continue
		}
		n, _ := strconv.ParseInt(rs.Annotations["deployment.kubernetes.io/revision"], 10, 64)
		rr := RolloutRevision{Object: toObject(&owned[i]), Revision: n, ReadyReplicas: rs.Status.ReadyReplicas, CreatedAt: rs.CreationTimestamp.Time, Images: []string{}}
		if rs.Spec.Replicas != nil {
			rr.Replicas = *rs.Spec.Replicas
		}
		for _, c := range rs.Spec.Template.Spec.Containers {
			rr.Images = append(rr.Images, c.Image)
		}
		// The template without the hash label the Deployment adds.
		tmpl := rs.Spec.Template.DeepCopy()
		delete(tmpl.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
		raw, err := json.Marshal(tmpl)
		if err != nil {
			continue
		}
		revs = append(revs, rev{rr, raw})
	}
	slices.SortFunc(revs, func(a, b rev) int { return cmp.Compare(a.Revision, b.Revision) })
	for i := range revs {
		if i > 0 {
			d, err := diff(revs[i-1].template, revs[i].template,
				"revision "+strconv.FormatInt(revs[i-1].Revision, 10), "revision "+strconv.FormatInt(revs[i].Revision, 10))
			if err != nil {
				s.fail(w, err)
				return
			}
			revs[i].Diff = d
		}
	}
	for i := len(revs) - 1; i >= 0; i-- {
		result = append(result, revs[i].RolloutRevision)
	}
	s.writeJSON(w, result)
}

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

// maxUsers is the number of users the object page lists.
const maxUsers = 200

// User is a workload or Pod which references an object, and how.
type User struct {
	Object
	How []string `json:"how"`
	// Missing: the keys of a ConfigMap it references which the ConfigMap
	// does not have (not optional ones), and where: "key mode (env MODE
	// of container app)". The container does not start
	// (CreateContainerConfigError) or the volume is not mounted.
	Missing []string `json:"missing,omitempty"`
}

type usedBy struct {
	// Supported: the object is of a kind Pods reference (ConfigMap,
	// Secret, PersistentVolumeClaim, ServiceAccount).
	Supported bool   `json:"supported"`
	Users     []User `json:"users"`
	More      bool   `json:"more,omitempty"`
}

// podTemplateResources are the stored resources with a Pod template, and
// how to find it in their spec. Pods come last: only those without an
// owner are listed (the others through their workload).
var podTemplateResources = []struct {
	gr       schema.GroupResource
	template func(spec json.RawMessage) (*corev1.PodSpec, error)
}{
	{schema.GroupResource{Group: "apps", Resource: "deployments"}, templateSpec},
	{schema.GroupResource{Group: "apps", Resource: "statefulsets"}, templateSpec},
	{schema.GroupResource{Group: "apps", Resource: "daemonsets"}, templateSpec},
	{schema.GroupResource{Group: "apps", Resource: "replicasets"}, templateSpec},
	{schema.GroupResource{Group: "batch", Resource: "jobs"}, templateSpec},
	{schema.GroupResource{Group: "batch", Resource: "cronjobs"}, cronJobSpec},
	{schema.GroupResource{Group: "argoproj.io", Resource: "rollouts"}, templateSpec},
	{podResource, podSpec},
}

func templateSpec(spec json.RawMessage) (*corev1.PodSpec, error) {
	var s struct {
		Template struct {
			Spec corev1.PodSpec `json:"spec"`
		} `json:"template"`
	}
	err := json.Unmarshal(spec, &s)
	return &s.Template.Spec, err
}

func cronJobSpec(spec json.RawMessage) (*corev1.PodSpec, error) {
	var s struct {
		JobTemplate struct {
			Spec json.RawMessage `json:"spec"`
		} `json:"jobTemplate"`
	}
	if err := json.Unmarshal(spec, &s); err != nil || s.JobTemplate.Spec == nil {
		return &corev1.PodSpec{}, err
	}
	return templateSpec(s.JobTemplate.Spec)
}

func podSpec(spec json.RawMessage) (*corev1.PodSpec, error) {
	var s corev1.PodSpec
	err := json.Unmarshal(spec, &s)
	return &s, err
}

// usedBy serves the workloads and Pods (those without an owner) of the
// namespace which reference a ConfigMap, Secret, PersistentVolumeClaim or
// ServiceAccount: what a change of it affects.
func (s *Server) usedBy(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	self, _, err := s.Store.ObjectByUID(ctx, r.PathValue("uid"))
	if err != nil {
		s.fail(w, err)
		return
	}
	res := usedBy{Users: []User{}}
	if self.GVR.Group == "scheduling.k8s.io" && self.GVR.Resource == "priorityclasses" {
		res.Supported = true
		if res.Users, res.More, err = s.priorityUsers(ctx, self.Name); err != nil {
			s.fail(w, err)
			return
		}
		s.writeJSON(w, res)
		return
	}
	if self.GVR.Group == "storage.k8s.io" && self.GVR.Resource == "storageclasses" {
		res.Supported = true
		if res.Users, res.More, err = s.classUsers(ctx, self.Name); err != nil {
			s.fail(w, err)
			return
		}
		s.writeJSON(w, res)
		return
	}
	if self.GVR.Group != "" || !slices.Contains([]string{"configmaps", "secrets", "persistentvolumeclaims", "serviceaccounts"}, self.GVR.Resource) {
		s.writeJSON(w, res)
		return
	}
	res.Supported = true
	res.Users, res.More, err = s.usersOf(ctx, self.GVR.Resource, self.Namespace, self.Name)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, res)
}

// usersOf scans the live objects with a Pod template in namespace for
// references to the object of resource and name.
func (s *Server) usersOf(ctx context.Context, resource, namespace, name string) ([]User, bool, error) {
	users := []User{}
	more := false
	// A Pod without serviceAccountName runs as "default": its name is
	// not in the object then.
	quick := []byte(`"` + name + `"`)
	anyObject := resource == "serviceaccounts" && name == "default"
	// The keys of a ConfigMap (nil: not known, nothing is marked);
	// dataKeys: those of data, the only ones an env var can take.
	var keys, dataKeys map[string]bool
	if resource == "configmaps" {
		_, object, err := s.Store.LiveObject(ctx, schema.GroupResource{Resource: "configmaps"}, namespace, name)
		if err != nil {
			return nil, false, err
		}
		if object != nil {
			var cm corev1.ConfigMap
			if json.Unmarshal(object, &cm) == nil {
				keys, dataKeys = map[string]bool{}, map[string]bool{}
				for k := range cm.Data {
					keys[k], dataKeys[k] = true, true
				}
				for k := range cm.BinaryData {
					keys[k] = true
				}
			}
		}
	}
	for _, tr := range podTemplateResources {
		// The PVCs of a StatefulSet are named <template>-<statefulset>-<n>:
		// not in its object.
		claims := resource == "persistentvolumeclaims" && tr.gr.Resource == "statefulsets"
		err := s.Store.LiveObjectsIn(ctx, tr.gr, namespace, func(row store.ObjectRow, data []byte) error {
			if !anyObject && !claims && !bytes.Contains(data, quick) {
				return nil
			}
			var obj struct {
				Metadata struct {
					OwnerReferences []struct {
						Kind       string `json:"kind"`
						Controller bool   `json:"controller"`
					} `json:"ownerReferences"`
				} `json:"metadata"`
				Spec json.RawMessage `json:"spec"`
			}
			// Not decodable: not listed.
			_ = json.Unmarshal(data, &obj)
			if obj.Spec == nil {
				return nil
			}
			// Those a listed workload controls are listed through it (a
			// ReplicaSet through its Deployment, a Pod through its
			// workload); not those of other controllers (operators).
			for _, ref := range obj.Metadata.OwnerReferences {
				if ref.Controller && listedKinds[ref.Kind] {
					return nil
				}
			}
			// Not decodable: an empty spec, no references.
			spec, _ := tr.template(obj.Spec)
			how := references(spec, resource, name)
			if claims {
				how = append(how, claimTemplates(obj.Spec, row.Name, name)...)
			}
			if len(how) == 0 {
				return nil
			}
			if len(users) == maxUsers {
				more = true
				return errEnough
			}
			u := User{Object: toObject(&row), How: how}
			// A finished or terminating Pod does not start again.
			if keys != nil && (tr.gr != podResource || !podDone(data)) {
				u.Missing = missingKeys(spec, name, keys, dataKeys)
			}
			users = append(users, u)
			return nil
		})
		if errors.Is(err, errEnough) {
			return users, true, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
	if resource == "secrets" {
		var err error
		if users, more, err = s.secretUsers(ctx, users, namespace, name); err != nil {
			return nil, false, err
		}
	}
	return users, more, nil
}

// errEnough ends a scan with maxUsers found.
var errEnough = errors.New("enough")

// listedKinds: the kinds of podTemplateResources.
var listedKinds = map[string]bool{
	"Deployment": true, "StatefulSet": true, "DaemonSet": true, "ReplicaSet": true,
	"Job": true, "CronJob": true, "Rollout": true,
}

// secretUsers adds the ServiceAccounts (secrets, imagePullSecrets) and
// Ingresses (tls) of the namespace which name the Secret.
func (s *Server) secretUsers(ctx context.Context, users []User, namespace, name string) ([]User, bool, error) {
	quick := []byte(`"` + name + `"`)
	scan := func(gr schema.GroupResource, how func(data []byte) []string) error {
		return s.Store.LiveObjectsIn(ctx, gr, namespace, func(row store.ObjectRow, data []byte) error {
			if !bytes.Contains(data, quick) {
				return nil
			}
			h := how(data)
			if len(h) == 0 {
				return nil
			}
			if len(users) == maxUsers {
				return errEnough
			}
			users = append(users, User{Object: toObject(&row), How: h})
			return nil
		})
	}
	err := scan(schema.GroupResource{Resource: "serviceaccounts"}, func(data []byte) []string {
		var sa corev1.ServiceAccount
		_ = json.Unmarshal(data, &sa)
		var how []string
		for _, ref := range sa.Secrets {
			if ref.Name == name {
				how = append(how, "secrets")
			}
		}
		for _, ref := range sa.ImagePullSecrets {
			if ref.Name == name {
				how = append(how, "imagePullSecrets")
			}
		}
		return how
	})
	if err == nil {
		err = scan(schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}, func(data []byte) []string {
			var ing struct {
				Spec struct {
					TLS []struct {
						SecretName string `json:"secretName"`
					} `json:"tls"`
				} `json:"spec"`
			}
			_ = json.Unmarshal(data, &ing)
			for _, t := range ing.Spec.TLS {
				if t.SecretName == name {
					return []string{"tls"}
				}
			}
			return nil
		})
	}
	if errors.Is(err, errEnough) {
		return users, true, nil
	}
	return users, false, err
}

// references says how a Pod spec references the object of resource and
// name: "env FOO of container app", "volume data", ...
func references(spec *corev1.PodSpec, resource, name string) []string {
	var how []string
	add := func(s string) {
		if !slices.Contains(how, s) {
			how = append(how, s)
		}
	}
	switch resource {
	case "serviceaccounts":
		sa := spec.ServiceAccountName
		if sa == "" {
			sa = "default"
		}
		if sa == name {
			add("serviceAccountName")
		}
		return how
	case "persistentvolumeclaims":
		for _, v := range spec.Volumes {
			if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == name {
				add("volume " + v.Name)
			}
		}
		return how
	}
	configMap := resource == "configmaps"
	for _, v := range spec.Volumes {
		switch {
		case configMap && v.ConfigMap != nil && v.ConfigMap.Name == name,
			!configMap && v.Secret != nil && v.Secret.SecretName == name:
			add("volume " + v.Name)
		case !configMap && v.CSI != nil && v.CSI.NodePublishSecretRef != nil && v.CSI.NodePublishSecretRef.Name == name:
			add("volume " + v.Name + " (csi)")
		case v.Projected != nil:
			for _, src := range v.Projected.Sources {
				if configMap && src.ConfigMap != nil && src.ConfigMap.Name == name ||
					!configMap && src.Secret != nil && src.Secret.Name == name {
					add("volume " + v.Name)
				}
			}
		}
	}
	if !configMap {
		for _, ref := range spec.ImagePullSecrets {
			if ref.Name == name {
				add("imagePullSecrets")
			}
		}
	}
	containers := slices.Concat(spec.InitContainers, spec.Containers)
	for i := range spec.EphemeralContainers {
		containers = append(containers, corev1.Container(spec.EphemeralContainers[i].EphemeralContainerCommon))
	}
	for i := range containers {
		c := &containers[i]
		for _, from := range c.EnvFrom {
			if configMap && from.ConfigMapRef != nil && from.ConfigMapRef.Name == name ||
				!configMap && from.SecretRef != nil && from.SecretRef.Name == name {
				add("envFrom of container " + c.Name)
			}
		}
		for _, env := range c.Env {
			if env.ValueFrom == nil {
				continue
			}
			if configMap && env.ValueFrom.ConfigMapKeyRef != nil && env.ValueFrom.ConfigMapKeyRef.Name == name ||
				!configMap && env.ValueFrom.SecretKeyRef != nil && env.ValueFrom.SecretKeyRef.Name == name {
				add("env " + env.Name + " of container " + c.Name)
			}
		}
	}
	return how
}

// podDone: a Pod is finished (Succeeded, Failed) or terminating.
func podDone(object []byte) bool {
	var p struct {
		Metadata struct {
			DeletionTimestamp *string `json:"deletionTimestamp"`
		} `json:"metadata"`
		Status struct {
			Phase corev1.PodPhase `json:"phase"`
		} `json:"status"`
	}
	_ = json.Unmarshal(object, &p)
	return p.Metadata.DeletionTimestamp != nil || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed
}

// missingKeys: the keys of the ConfigMap name a Pod spec references (not
// optionally) which it does not have, and where: a volume item takes one
// of keys (data and binaryData), an env var one of dataKeys (data only).
func missingKeys(spec *corev1.PodSpec, name string, keys, dataKeys map[string]bool) []string {
	var missing []string
	add := func(key, where string, have map[string]bool) {
		if !have[key] {
			if m := "key " + key + " (" + where + ")"; !slices.Contains(missing, m) {
				missing = append(missing, m)
			}
		}
	}
	items := func(src *corev1.ConfigMapProjection, where string) {
		if src == nil || src.Name != name || src.Optional != nil && *src.Optional {
			return
		}
		for _, it := range src.Items {
			add(it.Key, where, keys)
		}
	}
	for _, v := range spec.Volumes {
		if v.ConfigMap != nil {
			items(&corev1.ConfigMapProjection{LocalObjectReference: v.ConfigMap.LocalObjectReference, Items: v.ConfigMap.Items, Optional: v.ConfigMap.Optional}, "volume "+v.Name)
		}
		if v.Projected != nil {
			for _, src := range v.Projected.Sources {
				items(src.ConfigMap, "volume "+v.Name)
			}
		}
	}
	containers := slices.Concat(spec.InitContainers, spec.Containers)
	for i := range spec.EphemeralContainers {
		containers = append(containers, corev1.Container(spec.EphemeralContainers[i].EphemeralContainerCommon))
	}
	for i := range containers {
		c := &containers[i]
		for _, env := range c.Env {
			if env.ValueFrom == nil || env.ValueFrom.ConfigMapKeyRef == nil {
				continue
			}
			ref := env.ValueFrom.ConfigMapKeyRef
			if ref.Name == name && (ref.Optional == nil || !*ref.Optional) {
				add(ref.Key, "env "+env.Name+" of container "+c.Name, dataKeys)
			}
		}
	}
	return missing
}

// claimTemplates: the volumeClaimTemplates of a StatefulSet (named
// statefulset) whose PVCs include claim.
func claimTemplates(spec json.RawMessage, statefulset, claim string) []string {
	var s struct {
		VolumeClaimTemplates []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		} `json:"volumeClaimTemplates"`
	}
	_ = json.Unmarshal(spec, &s)
	var how []string
	for _, t := range s.VolumeClaimTemplates {
		prefix := t.Metadata.Name + "-" + statefulset + "-"
		if rest, ok := strings.CutPrefix(claim, prefix); ok && rest != "" && strings.Trim(rest, "0123456789") == "" {
			how = append(how, "volumeClaimTemplate "+t.Metadata.Name)
		}
	}
	return how
}

// classUsers: the PVCs and PVs (all namespaces) of a StorageClass; a PVC
// without storageClassName (the default class) is not counted: which class
// is the default can change.
func (s *Server) classUsers(ctx context.Context, class string) ([]User, bool, error) {
	users := []User{}
	quick := []byte(`"storageClassName":"` + class + `"`)
	for _, gr := range []schema.GroupResource{pvcResource, pvResource} {
		err := s.Store.LiveObjectsOf(ctx, gr, func(row store.ObjectRow, data []byte) error {
			if !bytes.Contains(data, quick) {
				return nil
			}
			if len(users) == maxUsers {
				return errEnough
			}
			users = append(users, User{Object: toObject(&row), How: []string{"storageClassName"}})
			return nil
		})
		if errors.Is(err, errEnough) {
			return users, true, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
	return users, false, nil
}

// priorityUsers: the workloads (all namespaces; Pods and the ReplicaSets
// and Jobs a listed workload controls through it) whose Pods run with a
// PriorityClass.
func (s *Server) priorityUsers(ctx context.Context, class string) ([]User, bool, error) {
	users := []User{}
	quick := []byte(`"priorityClassName":"` + class + `"`)
	for _, tr := range podTemplateResources {
		err := s.Store.LiveObjectsOf(ctx, tr.gr, func(row store.ObjectRow, data []byte) error {
			if !bytes.Contains(data, quick) {
				return nil
			}
			var obj struct {
				Metadata struct {
					OwnerReferences []struct {
						Kind       string `json:"kind"`
						Controller bool   `json:"controller"`
					} `json:"ownerReferences"`
				} `json:"metadata"`
				Spec json.RawMessage `json:"spec"`
			}
			// Not decodable: not listed.
			_ = json.Unmarshal(data, &obj)
			for _, ref := range obj.Metadata.OwnerReferences {
				if ref.Controller && listedKinds[ref.Kind] {
					return nil
				}
			}
			spec, _ := tr.template(obj.Spec)
			if spec == nil || spec.PriorityClassName != class {
				return nil
			}
			if len(users) == maxUsers {
				return errEnough
			}
			users = append(users, User{Object: toObject(&row), How: []string{"priorityClassName"}})
			return nil
		})
		if errors.Is(err, errEnough) {
			return users, true, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
	return users, false, nil
}

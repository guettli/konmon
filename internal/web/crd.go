package web

import (
	"context"
	"encoding/json"
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// crdResource is the resource of CustomResourceDefinitions.
const crdResource = "customresourcedefinitions.apiextensions.k8s.io"

// CRDVersion is one version of a CustomResourceDefinition.
type CRDVersion struct {
	Name       string `json:"name"`
	Served     bool   `json:"served"`
	Storage    bool   `json:"storage"`
	Deprecated bool   `json:"deprecated,omitempty"`
	// Warning: the deprecation warning clients get.
	Warning string `json:"warning,omitempty"`
}

// CRDInfo summarizes a CustomResourceDefinition: what it defines, its
// versions, and how many objects of it konmon stores.
type CRDInfo struct {
	Kind     string       `json:"kind"`
	Resource string       `json:"resource"` // plural.group, as the Objects page takes it
	Scope    string       `json:"scope"`
	Versions []CRDVersion `json:"versions"`
	// StoredVersions: the versions objects may still be stored in in
	// etcd; Migrate: those of them which are not the storage version:
	// before one can be removed from spec.versions, every object must be
	// rewritten (storage migration) and it removed from storedVersions.
	StoredVersions []string `json:"storedVersions"`
	Migrate        []string `json:"migrate,omitempty"`
	// NotServed: those of Migrate no longer served: the next step is to
	// remove them, the migration is due.
	NotServed []string `json:"notServed,omitempty"`
	// Objects: the stored objects of it (not deleted).
	Objects int `json:"objects"`
}

// crdInfo summarizes a stored CustomResourceDefinition; nil for others.
func (s *Server) crdInfo(ctx context.Context, resource string, data []byte) (*CRDInfo, error) {
	if resource != crdResource {
		return nil, nil
	}
	var crd struct {
		Spec struct {
			Group string `json:"group"`
			Names struct {
				Plural string `json:"plural"`
				Kind   string `json:"kind"`
			} `json:"names"`
			Scope    string `json:"scope"`
			Versions []struct {
				Name               string `json:"name"`
				Served             bool   `json:"served"`
				Storage            bool   `json:"storage"`
				Deprecated         bool   `json:"deprecated"`
				DeprecationWarning string `json:"deprecationWarning"`
			} `json:"versions"`
		} `json:"spec"`
		Status struct {
			StoredVersions []string `json:"storedVersions"`
		} `json:"status"`
	}
	// Not decodable: an empty summary.
	_ = json.Unmarshal(data, &crd)
	info := &CRDInfo{
		Kind: crd.Spec.Names.Kind, Resource: formatGR(crd.Spec.Group, crd.Spec.Names.Plural), Scope: crd.Spec.Scope,
		Versions: []CRDVersion{}, StoredVersions: crd.Status.StoredVersions,
	}
	if info.StoredVersions == nil {
		info.StoredVersions = []string{}
	}
	served, storage := map[string]bool{}, map[string]bool{}
	for _, v := range crd.Spec.Versions {
		info.Versions = append(info.Versions, CRDVersion{Name: v.Name, Served: v.Served, Storage: v.Storage, Deprecated: v.Deprecated, Warning: v.DeprecationWarning})
		served[v.Name], storage[v.Name] = v.Served, v.Storage
	}
	for _, v := range info.StoredVersions {
		if storage[v] || slices.Contains(info.Migrate, v) {
			continue
		}
		info.Migrate = append(info.Migrate, v)
		if !served[v] {
			info.NotServed = append(info.NotServed, v)
		}
	}
	var err error
	info.Objects, err = s.Store.CountLive(ctx, schema.GroupResource{Group: crd.Spec.Group, Resource: crd.Spec.Names.Plural})
	if err != nil {
		return nil, err
	}
	return info, nil
}

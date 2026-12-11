package checks

import (
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// metadataOnly resource types are only read as metadata (apiVersion, kind
// and metadata, without the annotations which hold a copy of the object),
// and only for a check which names them: "*" never includes them. They hold
// credentials: Secrets, and the tokens of Rancher. Rancher keeps its API
// tokens (Token, SamlToken) in plain text while its feature token-hashing
// is off, and a ClusterRegistrationToken holds the token which registers a
// cluster, also in its commands and manifest URL.
var metadataOnly = []schema.GroupResource{
	{Resource: "secrets"},
	{Group: "management.cattle.io", Resource: "tokens"},
	{Group: "management.cattle.io", Resource: "samltokens"},
	{Group: "management.cattle.io", Resource: "clusterregistrationtokens"},
}

// deprecated resource types are never included by "*": reading them makes
// the API server log a deprecation warning, and a newer type holds the same
// data. A check which names one still gets it.
var deprecated = []schema.GroupResource{
	{Resource: "endpoints"},         // v1.33: discovery.k8s.io/v1 EndpointSlice
	{Resource: "componentstatuses"}, // v1.19: /livez and /readyz
}

// Deprecated reports whether "*" leaves out a type which the API server
// marks as deprecated: v1 Endpoints and ComponentStatuses.
func Deprecated(gr schema.GroupResource) bool {
	for _, d := range deprecated {
		if d == gr {
			return true
		}
	}
	return false
}

// Denied reports whether a resource type must never be read: subresources.
func Denied(gr schema.GroupResource) bool {
	return strings.Contains(gr.Resource, "/")
}

// MetadataOnly reports whether konmon reads only the metadata of a type:
// Secrets and the tokens of Rancher. The API server never sends their data; the
// annotations which hold a copy of it are dropped on arrival.
func MetadataOnly(gr schema.GroupResource) bool {
	for _, m := range metadataOnly {
		if m == gr {
			return true
		}
	}
	return false
}

// ParseResource parses "resource" (core group) or "resource.group", like
// kubectl does for the full form: "pods", "deployments.apps",
// "ingresses.networking.k8s.io". A name without a dot is always the core
// group, so it never matches a custom resource of the same name. Case does
// not matter: resource and group names are always lowercase.
func ParseResource(s string) (schema.GroupResource, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "*" {
		return schema.GroupResource{}, fmt.Errorf("invalid resource %q", s)
	}
	resource, group, _ := strings.Cut(s, ".")
	if resource == "" || strings.ContainsAny(s, "/* ") {
		return schema.GroupResource{}, fmt.Errorf("invalid resource %q: use resource or resource.group", s)
	}
	return schema.GroupResource{Group: group, Resource: resource}, nil
}

// FormatResource is the inverse of ParseResource.
func FormatResource(gr schema.GroupResource) string {
	if gr.Group == "" {
		return gr.Resource
	}
	return gr.Resource + "." + gr.Group
}

// resourceSet matches resource types: all ("*") and a fixed set. "*" does
// not include the MetadataOnly and Deprecated types: a check has to name
// them.
type resourceSet struct {
	all bool
	set map[schema.GroupResource]struct{}
}

func parseResourceSet(patterns []string, allowAll bool) (resourceSet, error) {
	rs := resourceSet{set: map[schema.GroupResource]struct{}{}}
	for _, p := range patterns {
		if p == "*" {
			if !allowAll {
				return rs, errors.New(`"*" is not allowed here`)
			}
			rs.all = true
			continue
		}
		gr, err := ParseResource(p)
		if err != nil {
			return rs, err
		}
		rs.set[gr] = struct{}{}
	}
	return rs, nil
}

// named reports whether the set lists the type itself, not only by "*".
func (rs resourceSet) named(gr schema.GroupResource) bool {
	_, ok := rs.set[gr]
	return ok
}

func (rs resourceSet) contains(gr schema.GroupResource) bool {
	if _, ok := rs.set[gr]; ok {
		return true
	}
	return rs.all && !MetadataOnly(gr) && !Deprecated(gr)
}

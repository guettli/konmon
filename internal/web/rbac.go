package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

var (
	roleResource               = schema.GroupResource{Group: rbacv1.GroupName, Resource: "roles"}
	clusterRoleResource        = schema.GroupResource{Group: rbacv1.GroupName, Resource: "clusterroles"}
	roleBindingResource        = schema.GroupResource{Group: rbacv1.GroupName, Resource: "rolebindings"}
	clusterRoleBindingResource = schema.GroupResource{Group: rbacv1.GroupName, Resource: "clusterrolebindings"}
)

// RoleRef is the role a binding grants: its kind and name, linked when it
// is stored; Missing: konmon stores its kind but not this one.
type RoleRef struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	UID     string `json:"uid,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// Subject is one subject of a binding; UID: the stored ServiceAccount.
type Subject struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	UID       string `json:"uid,omitempty"`
}

// BindingInfo is a RoleBinding or ClusterRoleBinding: its role and who it
// grants it to.
type BindingInfo struct {
	Role     RoleRef   `json:"role"`
	Subjects []Subject `json:"subjects"`
}

// roleOf resolves the roleRef of a binding in namespace ("" for a
// ClusterRoleBinding). stored remembers per type whether konmon stores
// any (then a role not stored is missing).
func (s *Server) roleOf(ctx context.Context, namespace string, ref rbacv1.RoleRef, stored map[schema.GroupResource]bool) (RoleRef, error) {
	r := RoleRef{Kind: ref.Kind, Name: ref.Name}
	gr, ns := clusterRoleResource, ""
	switch ref.Kind {
	case "ClusterRole":
	case "Role":
		gr, ns = roleResource, namespace
	default:
		return r, nil
	}
	row, _, err := s.Store.LiveObject(ctx, gr, ns, ref.Name)
	if err != nil || row != nil {
		if row != nil {
			r.UID = row.UID
		}
		return r, err
	}
	// Not stored: missing, unless konmon stores none of the kind (it is
	// excluded, or the database is of another cluster).
	exists, ok := stored[gr]
	if !ok {
		if exists, err = s.Store.AnyLive(ctx, gr); err != nil {
			return r, err
		}
		stored[gr] = exists
	}
	r.Missing = exists
	return r, nil
}

// bindingInfo summarizes a stored RoleBinding or ClusterRoleBinding; nil
// for others.
func (s *Server) bindingInfo(ctx context.Context, resource, namespace string, data []byte) (*BindingInfo, error) {
	if resource != roleBindingResource.String() && resource != clusterRoleBindingResource.String() {
		return nil, nil
	}
	var b rbacv1.RoleBinding // a ClusterRoleBinding has the same fields
	_ = json.Unmarshal(data, &b)
	role, err := s.roleOf(ctx, namespace, b.RoleRef, map[schema.GroupResource]bool{})
	if err != nil {
		return nil, err
	}
	info := &BindingInfo{Role: role, Subjects: []Subject{}}
	for _, sub := range b.Subjects {
		x := Subject{Kind: sub.Kind, Namespace: sub.Namespace, Name: sub.Name}
		if sub.Kind == rbacv1.ServiceAccountKind {
			if x.Namespace == "" {
				x.Namespace = namespace // a RoleBinding's own
			}
			row, _, err := s.Store.LiveObject(ctx, schema.GroupResource{Resource: "serviceaccounts"}, x.Namespace, x.Name)
			if err != nil {
				return nil, err
			}
			if row != nil {
				x.UID = row.UID
			}
		}
		info.Subjects = append(info.Subjects, x)
	}
	return info, nil
}

// Grant is a binding which grants a role to a ServiceAccount, and how it
// names it.
type Grant struct {
	Binding Object  `json:"binding"`
	Role    RoleRef `json:"role"`
	// Via: the subject which names the ServiceAccount: "ServiceAccount",
	// or a group or user it belongs to, like "Group
	// system:serviceaccounts:shop".
	Via string `json:"via"`
}

// bindings serves the RoleBindings (of all namespaces) and
// ClusterRoleBindings which grant a role to a ServiceAccount; for other
// objects none.
func (s *Server) bindings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	self, _, err := s.Store.ObjectByUID(ctx, r.PathValue("uid"))
	if err != nil {
		s.fail(w, err)
		return
	}
	grants := []Grant{}
	if self.GVR.Group != "" || self.GVR.Resource != "serviceaccounts" {
		s.writeJSON(w, grants)
		return
	}
	// The matches first, their roles after the scan: a query inside the
	// scan would wait for a second connection of the pool (two with
	// konmon run), which two such requests at once never get.
	type match struct {
		row store.ObjectRow
		ref rbacv1.RoleRef
		via string
	}
	var matches []match
	for _, gr := range []schema.GroupResource{roleBindingResource, clusterRoleBindingResource} {
		err := s.Store.LiveObjectsOf(ctx, gr, func(row store.ObjectRow, data []byte) error {
			// Not decodable: no subjects, no match.
			var b rbacv1.RoleBinding
			_ = json.Unmarshal(data, &b)
			if via := grantedVia(b.Subjects, row.Namespace, self.Namespace, self.Name); via != "" {
				matches = append(matches, match{row: row, ref: b.RoleRef, via: via})
			}
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	stored := map[schema.GroupResource]bool{}
	for _, m := range matches {
		role, err := s.roleOf(ctx, m.row.Namespace, m.ref, stored)
		if err != nil {
			s.fail(w, err)
			return
		}
		grants = append(grants, Grant{Binding: toObject(&m.row), Role: role, Via: m.via})
	}
	// Those which name it first, then those of groups of ServiceAccounts,
	// those of all authenticated users last; then by namespace
	// (cluster-wide first) and name.
	slices.SortStableFunc(grants, func(a, b Grant) int {
		if c := viaRank(a.Via) - viaRank(b.Via); c != 0 {
			return c
		}
		if c := strings.Compare(a.Binding.Namespace, b.Binding.Namespace); c != 0 {
			return c
		}
		return strings.Compare(a.Binding.Name, b.Binding.Name)
	})
	s.writeJSON(w, grants)
}

// viaRank: how specific a subject is which names a ServiceAccount.
func viaRank(via string) int {
	switch {
	case via == "Group system:authenticated":
		return 2
	case strings.HasPrefix(via, "Group "):
		return 1
	}
	return 0
}

// grantedVia reports how subjects of a binding in bindingNS ("" for a
// ClusterRoleBinding) name the ServiceAccount namespace/name: directly,
// by its user name, or by a group all ServiceAccounts (of its namespace)
// or all authenticated users are in; "" if not.
func grantedVia(subjects []rbacv1.Subject, bindingNS, namespace, name string) string {
	via := ""
	for _, sub := range subjects {
		switch sub.Kind {
		case rbacv1.ServiceAccountKind:
			ns := sub.Namespace
			if ns == "" {
				ns = bindingNS
			}
			if ns == namespace && sub.Name == name {
				return rbacv1.ServiceAccountKind
			}
		case rbacv1.UserKind:
			if sub.Name == "system:serviceaccount:"+namespace+":"+name {
				via = "User " + sub.Name
			}
		case rbacv1.GroupKind:
			if via == "" && (sub.Name == "system:serviceaccounts" || sub.Name == "system:serviceaccounts:"+namespace || sub.Name == "system:authenticated") {
				via = "Group " + sub.Name
			}
		}
	}
	return via
}

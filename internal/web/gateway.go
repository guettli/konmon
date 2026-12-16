package web

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const gatewayGroup = "gateway.networking.k8s.io"

var (
	gatewayResource      = schema.GroupResource{Group: gatewayGroup, Resource: "gateways"}
	gatewayClassResource = schema.GroupResource{Group: gatewayGroup, Resource: "gatewayclasses"}
	routeResources       = []schema.GroupResource{
		{Group: gatewayGroup, Resource: "httproutes"},
		{Group: gatewayGroup, Resource: "grpcroutes"},
	}
)

// gwRef is a parentRef or backendRef of the Gateway API (the fields used).
type gwRef struct {
	Group       *string `json:"group"`
	Kind        *string `json:"kind"`
	Namespace   *string `json:"namespace"`
	Name        string  `json:"name"`
	SectionName *string `json:"sectionName"`
	Port        *int32  `json:"port"`
	Weight      *int32  `json:"weight"`
}

// target: the group, kind and namespace of a reference with the
// defaults of the API: a parent is a Gateway, a backend a Service, in the
// namespace of the route.
func (r *gwRef) target(defGroup, defKind, namespace string) (group, kind, ns string) {
	group, kind, ns = defGroup, defKind, namespace
	if r.Group != nil {
		group = *r.Group
	}
	if r.Kind != nil {
		kind = *r.Kind
	}
	if r.Namespace != nil {
		ns = *r.Namespace
	}
	return group, kind, ns
}

type gwRoute struct {
	Spec struct {
		Hostnames  []string `json:"hostnames"`
		ParentRefs []gwRef  `json:"parentRefs"`
		Rules      []struct {
			Matches []struct {
				Path *struct {
					Type  *string `json:"type"`
					Value *string `json:"value"`
				} `json:"path"`
				// HTTPRoute: a string; GRPCRoute: {type, service, method}.
				Method json.RawMessage `json:"method"`
			} `json:"matches"`
			BackendRefs []gwRef `json:"backendRefs"`
		} `json:"rules"`
	} `json:"spec"`
	Status struct {
		Parents []struct {
			ParentRef      gwRef              `json:"parentRef"`
			ControllerName string             `json:"controllerName"`
			Conditions     []metav1.Condition `json:"conditions"`
		} `json:"parents"`
	} `json:"status"`
}

// RouteParent is a Gateway (or, in a mesh, a Service) a route attaches
// to, with what its controller says about it.
type RouteParent struct {
	Ref      string `json:"ref"`
	UID      string `json:"uid,omitempty"`
	Linkable bool   `json:"linkable,omitempty"`
	// Conditions: "Accepted", "ResolvedRefs" with status and reason;
	// Problem: one of them is not True.
	Conditions []string `json:"conditions,omitempty"`
	Problem    bool     `json:"problem,omitempty"`
}

// RouteBackend is a backend of a rule of a route; Backend "" for a rule
// without one (a redirect, or filters only).
type RouteBackend struct {
	Rule    string `json:"rule"`
	Backend string `json:"backend"`
	UID     string `json:"uid,omitempty"`
	// Linkable: of a kind konmon looks up (a Service): no UID means it is
	// not stored.
	Linkable bool  `json:"linkable,omitempty"`
	Weight   int32 `json:"weight"`
	// NoPort: a Service backend needs a port.
	NoPort bool `json:"noPort,omitempty"`
}

// RouteInfo summarizes an HTTPRoute or GRPCRoute.
type RouteInfo struct {
	Hostnames []string       `json:"hostnames,omitempty"`
	Parents   []RouteParent  `json:"parents"`
	Backends  []RouteBackend `json:"backends"`
}

// routeInfo summarizes a stored HTTPRoute or GRPCRoute; nil for others.
func (s *Server) routeInfo(ctx context.Context, resource, namespace string, data []byte) (*RouteInfo, error) {
	if resource != routeResources[0].String() && resource != routeResources[1].String() {
		return nil, nil
	}
	var rt gwRoute
	_ = json.Unmarshal(data, &rt)
	cache := &uidCache{s: s, uids: map[string]string{}}
	info := &RouteInfo{Hostnames: rt.Spec.Hostnames, Parents: []RouteParent{}, Backends: []RouteBackend{}}
	for _, p := range rt.Spec.ParentRefs {
		group, kind, ns := p.target(gatewayGroup, "Gateway", namespace)
		rp := RouteParent{Ref: kind + " " + ns + "/" + p.Name}
		if p.SectionName != nil {
			rp.Ref += " (" + *p.SectionName + ")"
		}
		if p.Port != nil {
			rp.Ref += " port " + strconv.Itoa(int(*p.Port))
		}
		var gr *schema.GroupResource
		switch {
		case group == gatewayGroup && kind == "Gateway":
			gr = &gatewayResource
		case group == "" && kind == "Service": // a mesh (GAMMA)
			gr = &serviceResource
		}
		if gr != nil {
			uid, err := cache.uid(ctx, *gr, ns, p.Name)
			if err != nil {
				return nil, err
			}
			rp.UID, rp.Linkable = uid, true
		}
		// The status the controllers wrote for this parentRef.
		var statuses []int
		for i, st := range rt.Status.Parents {
			sg, sk, sns := st.ParentRef.target(gatewayGroup, "Gateway", namespace)
			if sg == group && sk == kind && sns == ns && st.ParentRef.Name == p.Name &&
				deref(st.ParentRef.SectionName) == deref(p.SectionName) && portOf(st.ParentRef.Port) == portOf(p.Port) {
				statuses = append(statuses, i)
			}
		}
		for _, i := range statuses {
			st := rt.Status.Parents[i]
			for _, c := range st.Conditions {
				text := c.Type + "=" + string(c.Status)
				// PartiallyInvalid is bad when True, the others when not.
				bad := c.Status != metav1.ConditionTrue
				if c.Type == "PartiallyInvalid" {
					bad = c.Status == metav1.ConditionTrue
				}
				if bad {
					rp.Problem = true
					text += " " + c.Reason
					if c.Message != "" {
						text += ": " + c.Message
					}
				}
				// Several controllers: say whose.
				if len(statuses) > 1 {
					text = st.ControllerName + ": " + text
				}
				rp.Conditions = append(rp.Conditions, text)
			}
		}
		info.Parents = append(info.Parents, rp)
	}
	for i, rule := range rt.Spec.Rules {
		var matches []string
		for _, m := range rule.Matches {
			var parts []string
			if method := matchMethod(m.Method); method != "" {
				parts = append(parts, method)
			}
			if m.Path != nil && m.Path.Value != nil {
				parts = append(parts, *m.Path.Value)
			}
			if len(parts) > 0 {
				matches = append(matches, strings.Join(parts, " "))
			}
		}
		name := strconv.Itoa(i + 1)
		if len(matches) > 0 {
			name += ": " + strings.Join(matches, ", ")
		}
		if len(rule.BackendRefs) == 0 {
			info.Backends = append(info.Backends, RouteBackend{Rule: name})
		}
		for _, b := range rule.BackendRefs {
			group, kind, ns := b.target("", "Service", namespace)
			rb := RouteBackend{Rule: name, Backend: kind + " " + ns + "/" + b.Name, Weight: 1}
			if b.Port != nil {
				rb.Backend += ":" + strconv.Itoa(int(*b.Port))
			}
			if b.Weight != nil {
				rb.Weight = *b.Weight
			}
			if group == "" && kind == "Service" {
				uid, err := cache.uid(ctx, serviceResource, ns, b.Name)
				if err != nil {
					return nil, err
				}
				rb.UID, rb.Linkable, rb.NoPort = uid, true, b.Port == nil
			}
			info.Backends = append(info.Backends, rb)
		}
	}
	return info, nil
}

// matchMethod: the method of an HTTPRoute match ("POST") or a GRPCRoute
// match ("package.Service/Method").
func matchMethod(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var http string
	if json.Unmarshal(raw, &http) == nil {
		return http
	}
	var grpc struct {
		Service string `json:"service"`
		Method  string `json:"method"`
	}
	_ = json.Unmarshal(raw, &grpc)
	switch {
	case grpc.Method == "":
		return grpc.Service
	case grpc.Service == "":
		return "*/" + grpc.Method
	}
	return grpc.Service + "/" + grpc.Method
}

func portOf(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// GatewayListener is a listener of a Gateway with its TLS certificates
// and how many routes attached to it.
type GatewayListener struct {
	Name           string    `json:"name"`
	Port           int32     `json:"port"`
	Protocol       string    `json:"protocol"`
	Hostname       string    `json:"hostname,omitempty"`
	Certificates   []RoleRef `json:"certificates,omitempty"`
	AttachedRoutes *int32    `json:"attachedRoutes,omitempty"`
	Problems       []string  `json:"problems,omitempty"`
}

// GatewayInfo summarizes a Gateway: its class and listeners.
type GatewayInfo struct {
	// Problems: conditions of the Gateway not True (Accepted, Programmed).
	Problems  []string          `json:"problems,omitempty"`
	Class     string            `json:"class"`
	ClassUID  string            `json:"classUid,omitempty"`
	Addresses []string          `json:"addresses,omitempty"`
	Listeners []GatewayListener `json:"listeners"`
}

// gatewayInfo summarizes a stored Gateway; nil for others.
func (s *Server) gatewayInfo(ctx context.Context, resource, namespace string, data []byte) (*GatewayInfo, error) {
	if resource != gatewayResource.String() {
		return nil, nil
	}
	var gw struct {
		Spec struct {
			GatewayClassName string `json:"gatewayClassName"`
			Listeners        []struct {
				Name     string  `json:"name"`
				Port     int32   `json:"port"`
				Protocol string  `json:"protocol"`
				Hostname *string `json:"hostname"`
				TLS      *struct {
					CertificateRefs []gwRef `json:"certificateRefs"`
				} `json:"tls"`
			} `json:"listeners"`
		} `json:"spec"`
		Status struct {
			Conditions []metav1.Condition `json:"conditions"`
			Addresses  []struct {
				Value string `json:"value"`
			} `json:"addresses"`
			Listeners []struct {
				Name           string             `json:"name"`
				AttachedRoutes int32              `json:"attachedRoutes"`
				Conditions     []metav1.Condition `json:"conditions"`
			} `json:"listeners"`
		} `json:"status"`
	}
	_ = json.Unmarshal(data, &gw)
	cache := &uidCache{s: s, uids: map[string]string{}}
	info := &GatewayInfo{Class: gw.Spec.GatewayClassName, Listeners: []GatewayListener{}}
	uid, err := cache.uid(ctx, gatewayClassResource, "", gw.Spec.GatewayClassName)
	if err != nil {
		return nil, err
	}
	info.ClassUID = uid
	for _, c := range gw.Status.Conditions {
		if c.Status != metav1.ConditionTrue {
			info.Problems = append(info.Problems, c.Type+"="+string(c.Status)+" "+c.Reason+": "+c.Message)
		}
	}
	for _, a := range gw.Status.Addresses {
		info.Addresses = append(info.Addresses, a.Value)
	}
	for _, l := range gw.Spec.Listeners {
		gl := GatewayListener{Name: l.Name, Port: l.Port, Protocol: l.Protocol, Hostname: deref(l.Hostname)}
		if l.TLS != nil {
			for _, c := range l.TLS.CertificateRefs {
				group, kind, ns := c.target("", "Secret", namespace)
				ref := RoleRef{Kind: kind, Name: ns + "/" + c.Name}
				if group == "" && kind == "Secret" {
					if ref.UID, err = cache.uid(ctx, schema.GroupResource{Resource: "secrets"}, ns, c.Name); err != nil {
						return nil, err
					}
				}
				gl.Certificates = append(gl.Certificates, ref)
			}
		}
		for _, st := range gw.Status.Listeners {
			if st.Name != l.Name {
				continue
			}
			n := st.AttachedRoutes
			gl.AttachedRoutes = &n
			for _, c := range st.Conditions {
				// Conflicted and Overlapping are problems when True.
				bad := c.Status != metav1.ConditionTrue
				if c.Type == "Conflicted" || c.Type == "OverlappingTLSConfig" {
					bad = c.Status == metav1.ConditionTrue
				}
				if bad {
					gl.Problems = append(gl.Problems, c.Type+"="+string(c.Status)+" "+c.Reason+": "+c.Message)
				}
			}
		}
		info.Listeners = append(info.Listeners, gl)
	}
	return info, nil
}

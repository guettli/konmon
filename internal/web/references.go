package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

var (
	ingressResource    = schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}
	apiServiceResource = schema.GroupResource{Group: "apiregistration.k8s.io", Resource: "apiservices"}
	webhookResources   = []schema.GroupResource{
		{Group: "admissionregistration.k8s.io", Resource: "validatingwebhookconfigurations"},
		{Group: "admissionregistration.k8s.io", Resource: "mutatingwebhookconfigurations"},
	}
)

// referencedBy serves what calls a Service: the Ingresses of its
// namespace whose backends name it, the webhook configurations and
// APIServices whose service is it, and how: what breaks when it is down.
func (s *Server) referencedBy(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	self, _, err := s.Store.ObjectByUID(ctx, r.PathValue("uid"))
	if err != nil {
		s.fail(w, err)
		return
	}
	users := []User{}
	if self.GVR.Group != "" || self.GVR.Resource != "services" || !self.DeletedAt.IsZero() {
		s.writeJSON(w, users)
		return
	}
	users, err = s.serviceUsers(ctx, self.Namespace, self.Name)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, users)
}

// serviceUsers: the Ingresses, webhook configurations and APIServices
// which call the Service namespace/name. Every scan only decodes: no
// query runs inside one.
func (s *Server) serviceUsers(ctx context.Context, namespace, name string) ([]User, error) {
	users := []User{}
	add := func(row store.ObjectRow, how []string) {
		if len(how) > 0 {
			users = append(users, User{Object: toObject(&row), How: how})
		}
	}
	err := s.Store.LiveObjectsIn(ctx, ingressResource, namespace, func(row store.ObjectRow, data []byte) error {
		var ing networkingv1.Ingress
		_ = json.Unmarshal(data, &ing)
		var how []string
		backend := func(b *networkingv1.IngressBackend, where string) {
			if b == nil || b.Service == nil || b.Service.Name != name {
				return
			}
			switch {
			case b.Service.Port.Name != "":
				where += " → " + b.Service.Port.Name
			case b.Service.Port.Number != 0:
				where += " → " + strconv.Itoa(int(b.Service.Port.Number))
			}
			if !slices.Contains(how, where) {
				how = append(how, where)
			}
		}
		backend(ing.Spec.DefaultBackend, "default backend")
		for _, rule := range ing.Spec.Rules {
			if rule.HTTP == nil {
				continue
			}
			host := rule.Host
			if host == "" {
				host = "*"
			}
			for _, p := range rule.HTTP.Paths {
				backend(&p.Backend, host+p.Path)
			}
		}
		add(row, how)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, gr := range webhookResources {
		err := s.Store.LiveObjectsOf(ctx, gr, func(row store.ObjectRow, data []byte) error {
			// Both kinds have the client config.
			var cfg admissionv1.ValidatingWebhookConfiguration
			_ = json.Unmarshal(data, &cfg)
			var how []string
			for _, wh := range cfg.Webhooks {
				if svc := wh.ClientConfig.Service; svc != nil && svc.Namespace == namespace && svc.Name == name {
					how = append(how, "webhook "+wh.Name)
				}
			}
			add(row, how)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	// Routes of the Gateway API, of all namespaces: a backendRef may name
	// a Service of another namespace (allowed by a ReferenceGrant there).
	for _, gr := range routeResources {
		err := s.Store.LiveObjectsOf(ctx, gr, func(row store.ObjectRow, data []byte) error {
			var rt gwRoute
			_ = json.Unmarshal(data, &rt)
			var how []string
			for i, rule := range rt.Spec.Rules {
				for _, b := range rule.BackendRefs {
					group, kind, ns := b.target("", "Service", row.Namespace)
					if group != "" || kind != "Service" || ns != namespace || b.Name != name {
						continue
					}
					where := "backend of rule " + strconv.Itoa(i+1)
					if b.Port != nil {
						where += " → " + strconv.Itoa(int(*b.Port))
					}
					if row.Namespace != namespace {
						where += " (from another namespace: needs a ReferenceGrant)"
					}
					if !slices.Contains(how, where) {
						how = append(how, where)
					}
				}
			}
			add(row, how)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	err = s.Store.LiveObjectsOf(ctx, apiServiceResource, func(row store.ObjectRow, data []byte) error {
		var api apiService
		_ = json.Unmarshal(data, &api)
		if svc := api.Spec.Service; svc != nil && svc.Namespace == namespace && svc.Name == name {
			add(row, []string{"serves " + api.groupVersion()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return users, nil
}

// apiService is what konmon reads of an APIService (kube-aggregator's
// types are not a dependency).
type apiService struct {
	Spec struct {
		Group   string `json:"group"`
		Version string `json:"version"`
		Service *struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
			Port      *int32 `json:"port"`
		} `json:"service"`
	} `json:"spec"`
}

func (a *apiService) groupVersion() string {
	if a.Spec.Group == "" {
		return a.Spec.Version
	}
	return a.Spec.Group + "/" + a.Spec.Version
}

// APIServiceInfo is an APIService in one line: the group/version it
// serves and where: locally (by the API server) or by a Service.
type APIServiceInfo struct {
	GroupVersion string `json:"groupVersion"`
	Service      string `json:"service,omitempty"`
	ServiceUID   string `json:"serviceUid,omitempty"`
}

// apiServiceInfo summarizes a stored APIService; nil for others.
func (s *Server) apiServiceInfo(ctx context.Context, resource string, data []byte) (*APIServiceInfo, error) {
	if resource != apiServiceResource.String() {
		return nil, nil
	}
	var api apiService
	_ = json.Unmarshal(data, &api)
	info := &APIServiceInfo{GroupVersion: api.groupVersion()}
	if svc := api.Spec.Service; svc != nil {
		info.Service = svc.Namespace + "/" + svc.Name
		row, _, err := s.Store.LiveObject(ctx, schema.GroupResource{Resource: "services"}, svc.Namespace, svc.Name)
		if err != nil {
			return nil, err
		}
		if row != nil {
			info.ServiceUID = row.UID
		}
	}
	return info, nil
}

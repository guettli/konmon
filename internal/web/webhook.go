package web

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Webhook is one webhook of a Validating- or
// MutatingWebhookConfiguration in one row: where it is called, what it
// intercepts, and what happens when it fails.
type Webhook struct {
	Name string `json:"name"`
	// Service namespace/name:port/path, linked by ServiceUID when stored;
	// or URL.
	Service    string `json:"service,omitempty"`
	ServiceUID string `json:"serviceUid,omitempty"`
	URL        string `json:"url,omitempty"`
	// FailurePolicy: Fail (the default) refuses the request when the
	// webhook cannot be reached.
	FailurePolicy string `json:"failurePolicy"`
	Timeout       int32  `json:"timeout"`
	SideEffects   string `json:"sideEffects,omitempty"`
	// Rules: "CREATE,UPDATE apps/v1 deployments (Namespaced)".
	Rules []string `json:"rules"`
	// Selectors: namespaceSelector and objectSelector, "" when they
	// select all.
	NamespaceSelector string `json:"namespaceSelector,omitempty"`
	ObjectSelector    string `json:"objectSelector,omitempty"`
	MatchConditions   int    `json:"matchConditions,omitempty"`
	// Reinvocation: IfNeeded for a mutating webhook called again after
	// other mutations.
	Reinvocation string `json:"reinvocation,omitempty"`
}

const (
	validatingResource = "validatingwebhookconfigurations.admissionregistration.k8s.io"
	mutatingResource   = "mutatingwebhookconfigurations.admissionregistration.k8s.io"
)

// webhooks lists the webhooks of a stored webhook configuration; nil for
// other objects.
func (s *Server) webhooks(ctx context.Context, resource string, data []byte) ([]Webhook, error) {
	if resource != validatingResource && resource != mutatingResource {
		return nil, nil
	}
	// Both kinds have the fields shown; a mutating one also
	// reinvocationPolicy.
	var cfg struct {
		Webhooks []struct {
			admissionv1.ValidatingWebhook
			ReinvocationPolicy *admissionv1.ReinvocationPolicyType `json:"reinvocationPolicy"`
		} `json:"webhooks"`
	}
	// Not decodable: no webhooks.
	_ = json.Unmarshal(data, &cfg)
	result := []Webhook{}
	// The UIDs of the Services looked up ("" not stored): the webhooks of
	// a configuration mostly call one.
	services := map[string]string{}
	for _, w := range cfg.Webhooks {
		h := Webhook{Name: w.Name, FailurePolicy: string(admissionv1.Fail), Timeout: 10, Rules: []string{}, MatchConditions: len(w.MatchConditions)}
		if w.FailurePolicy != nil {
			h.FailurePolicy = string(*w.FailurePolicy)
		}
		if w.TimeoutSeconds != nil {
			h.Timeout = *w.TimeoutSeconds
		}
		if w.SideEffects != nil {
			h.SideEffects = string(*w.SideEffects)
		}
		if w.ReinvocationPolicy != nil && *w.ReinvocationPolicy != admissionv1.NeverReinvocationPolicy {
			h.Reinvocation = string(*w.ReinvocationPolicy)
		}
		if svc := w.ClientConfig.Service; svc != nil {
			port := int32(443)
			if svc.Port != nil {
				port = *svc.Port
			}
			h.Service = svc.Namespace + "/" + svc.Name + ":" + strconv.Itoa(int(port))
			if svc.Path != nil {
				h.Service += *svc.Path
			}
			key := svc.Namespace + "/" + svc.Name
			uid, ok := services[key]
			if !ok {
				row, _, err := s.Store.LiveObject(ctx, schema.GroupResource{Resource: "services"}, svc.Namespace, svc.Name)
				if err != nil {
					return nil, err
				}
				if row != nil {
					uid = row.UID
				}
				services[key] = uid
			}
			h.ServiceUID = uid
		} else if w.ClientConfig.URL != nil {
			h.URL = *w.ClientConfig.URL
		}
		for _, r := range w.Rules {
			ops := make([]string, 0, len(r.Operations))
			for _, op := range r.Operations {
				ops = append(ops, string(op))
			}
			text := orNone(strings.Join(ops, ",")) + " " + groupsVersions(r.APIGroups, r.APIVersions) + " " + orNone(strings.Join(r.Resources, ","))
			if r.Scope != nil && *r.Scope != admissionv1.AllScopes {
				text += " (" + string(*r.Scope) + ")"
			}
			// Exact: not requests through an equivalent group/version.
			if w.MatchPolicy != nil && *w.MatchPolicy == admissionv1.Exact {
				text += " (exact)"
			}
			h.Rules = append(h.Rules, text)
		}
		h.NamespaceSelector = selectorText(w.NamespaceSelector)
		h.ObjectSelector = selectorText(w.ObjectSelector)
		result = append(result, h)
	}
	return result, nil
}

// groupsVersions: "apps/v1", "*/*", "core/v1" for the core group.
func groupsVersions(groups, versions []string) string {
	gs := make([]string, len(groups))
	for i, g := range groups {
		if g == "" {
			g = "core"
		}
		gs[i] = g
	}
	return orNone(strings.Join(gs, ",")) + "/" + orNone(strings.Join(versions, ","))
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// selectorText: a label selector as text; "" for none or one which
// selects all.
func selectorText(sel *metav1.LabelSelector) string {
	if sel == nil {
		return ""
	}
	s, err := metav1.LabelSelectorAsSelector(sel)
	if err != nil {
		return "invalid: " + err.Error()
	}
	return s.String()
}

package web

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

var quotaResource = schema.GroupResource{Resource: "resourcequotas"}

// QuotaItem is one resource of a ResourceQuota: used against hard.
type QuotaItem struct {
	Resource string `json:"resource"`
	Used     string `json:"used"`
	Hard     string `json:"hard"`
	// Percent of hard used; -1 if not known (no usage yet, hard 0).
	Percent float64 `json:"percent"`
	// Over: more is used than hard allows (hard lowered, or 0).
	Over bool `json:"over,omitempty"`
	// Spec: spec.hard when the quota controller has not taken it over
	// into status.hard yet (new or changed): admission still enforces
	// Hard.
	Spec string `json:"spec,omitempty"`
}

// QuotaInfo is a ResourceQuota: its resources with used against hard, and
// to which objects it applies.
type QuotaInfo struct {
	UID   string      `json:"uid,omitempty"`
	Name  string      `json:"name,omitempty"`
	Items []QuotaItem `json:"items"`
	// Scopes and ScopeSelector limit which objects count (e.g.
	// BestEffort, PriorityClass in (high)).
	Scopes []string `json:"scopes,omitempty"`
	// Pending: the quota controller has not computed the usage yet
	// (status.hard missing): spec.hard is shown.
	Pending bool `json:"pending,omitempty"`
}

// quotaInfo summarizes a stored ResourceQuota; nil for others.
func quotaInfo(gr string, data []byte) *QuotaInfo {
	if gr != "resourcequotas" {
		return nil
	}
	var q corev1.ResourceQuota
	// Not decodable: an empty summary.
	_ = json.Unmarshal(data, &q)
	info := &QuotaInfo{Items: []QuotaItem{}, Pending: len(q.Status.Hard) == 0 && len(q.Spec.Hard) > 0}
	names := map[corev1.ResourceName]bool{}
	for k := range q.Status.Hard {
		names[k] = true
	}
	for k := range q.Spec.Hard {
		names[k] = true
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		item := QuotaItem{Resource: string(name), Percent: -1}
		h, enforced := q.Status.Hard[name]
		spec, inSpec := q.Spec.Hard[name]
		if enforced {
			item.Hard = h.String()
		}
		if inSpec && (!enforced || spec.Cmp(h) != 0) {
			item.Spec = spec.String()
		}
		if u, ok := q.Status.Used[name]; ok {
			item.Used = u.String()
			if enforced {
				item.Percent, item.Over = percent(u, h), u.Cmp(h) > 0
			}
		}
		info.Items = append(info.Items, item)
	}
	for _, s := range q.Spec.Scopes {
		info.Scopes = append(info.Scopes, string(s))
	}
	if sel := q.Spec.ScopeSelector; sel != nil {
		for _, e := range sel.MatchExpressions {
			text := string(e.ScopeName) + " " + string(e.Operator)
			if len(e.Values) > 0 {
				text += " (" + strings.Join(e.Values, ", ") + ")"
			}
			info.Scopes = append(info.Scopes, text)
		}
	}
	return info
}

// percent of hard used; -1 for hard 0 (nothing may be used: Over says
// whether something is).
func percent(used, hard resource.Quantity) float64 {
	h := hard.AsApproximateFloat64()
	if h <= 0 {
		return -1
	}
	return 100 * used.AsApproximateFloat64() / h
}

// quotas serves the ResourceQuotas of ?namespace=.
func (s *Server) quotas(w http.ResponseWriter, r *http.Request) {
	ns := r.URL.Query().Get("namespace")
	if ns == "" {
		http.Error(w, "namespace: required", http.StatusBadRequest)
		return
	}
	result := []QuotaInfo{}
	err := s.Store.LiveObjectsIn(r.Context(), quotaResource, ns, func(row store.ObjectRow, data []byte) error {
		q := quotaInfo("resourcequotas", data)
		q.UID, q.Name = row.UID, row.Name
		result = append(result, *q)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, result)
}

// LimitItem is one limit of a LimitRange: per type and resource the
// default limit and request, min, max and the max limit/request ratio.
type LimitItem struct {
	Type           string `json:"type"`
	Resource       string `json:"resource"`
	Default        string `json:"default,omitempty"`
	DefaultRequest string `json:"defaultRequest,omitempty"`
	Min            string `json:"min,omitempty"`
	Max            string `json:"max,omitempty"`
	MaxRatio       string `json:"maxRatio,omitempty"`
}

// limitRange lists the limits of a stored LimitRange; nil for others.
func limitRange(gr string, data []byte) []LimitItem {
	if gr != "limitranges" {
		return nil
	}
	var lr corev1.LimitRange
	_ = json.Unmarshal(data, &lr)
	items := []LimitItem{}
	for _, l := range lr.Spec.Limits {
		names := map[corev1.ResourceName]bool{}
		for _, m := range []corev1.ResourceList{l.Default, l.DefaultRequest, l.Min, l.Max, l.MaxLimitRequestRatio} {
			for k := range m {
				names[k] = true
			}
		}
		get := func(m corev1.ResourceList, k corev1.ResourceName) string {
			if q, ok := m[k]; ok {
				return q.String()
			}
			return ""
		}
		for _, k := range slices.Sorted(maps.Keys(names)) {
			items = append(items, LimitItem{
				Type: string(l.Type), Resource: string(k), Default: get(l.Default, k), DefaultRequest: get(l.DefaultRequest, k),
				Min: get(l.Min, k), Max: get(l.Max, k), MaxRatio: get(l.MaxLimitRequestRatio, k),
			})
		}
	}
	return items
}

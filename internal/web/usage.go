package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/guettli/konmon/internal/usage"
)

// ContainerUsage is the observed use of a container of a workload, its
// resources and the requests konmon suggests (like suggest-requests).
type ContainerUsage struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Workload  string `json:"workload"`
	// UID of the workload; "" if it is not stored (deleted).
	UID       string `json:"uid,omitempty"`
	Container string `json:"container"`
	// Hours with samples; Enough: enough of them for a suggestion.
	Hours  float64 `json:"hours"`
	Enough bool    `json:"enough"`
	// Replicas: Pods of the workload now (spec.replicas; DaemonSet: Nodes).
	Replicas int64 `json:"replicas"`
	usage.ContainerResources
	// Observed use per Pod: cores and bytes.
	CPUPercentile float64 `json:"cpuPercentile"`
	CPUMax        float64 `json:"cpuMax"`
	MemoryPeak    int64   `json:"memoryPeak"`
	// Suggested requests (only if Enough).
	SuggestCPU    string `json:"suggestCpu,omitempty"`
	SuggestMemory string `json:"suggestMemory,omitempty"`
	// Request and suggestion as numbers (cores, bytes); -1 if unset.
	CPURequestCores    float64 `json:"cpuRequestCores"`
	MemoryRequestBytes float64 `json:"memoryRequestBytes"`
	SuggestCPUCores    float64 `json:"suggestCpuCores"`
	SuggestMemoryBytes float64 `json:"suggestMemoryBytes"`
	// AboveLimit: a suggested request is above the container's limit.
	AboveLimit bool `json:"aboveLimit,omitempty"`
	// Command sets the suggested requests; "" without a suggestion, for a
	// bare Pod (its resources cannot be changed) or above the limit.
	Command string `json:"command,omitempty"`
}

// usageReport serves the recorded usage: ?since= (a duration, default
// 168h), ?namespace=, ?minHours= (default 24), like suggest-requests.
func (s *Server) usageReport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := r.URL.Query()
	now := s.now()
	since := now.Add(-168 * time.Hour)
	if d := v.Get("since"); d != "" {
		dur, err := time.ParseDuration(d)
		if err != nil || dur <= 0 {
			http.Error(w, "since: a duration like 168h", http.StatusBadRequest)
			return
		}
		since = now.Add(-dur)
	}
	minHours := 24.0
	if m := v.Get("minHours"); m != "" {
		n, err := strconv.ParseFloat(m, 64)
		if err != nil || n < 0 {
			http.Error(w, "minHours: a number", http.StatusBadRequest)
			return
		}
		minHours = n
	}
	buckets, err := s.Store.Usage(ctx, since, v.Get("namespace"))
	if err != nil {
		s.fail(w, err)
		return
	}
	type workload struct {
		uid string
		obj map[string]any
	}
	workloads := map[string]*workload{}
	result := []ContainerUsage{}
	for _, st := range usage.Summarize(buckets, usage.Rule{CPUPercentile: 95, MemoryHeadroom: 0.15}) {
		hours := float64(st.Buckets)
		enough := hours >= minHours
		if usage.Batch(st.Kind) {
			enough = (st.Last.Sub(st.First) + time.Hour).Hours() >= minHours
		}
		c := ContainerUsage{
			Namespace: st.Namespace, Kind: st.Kind, Workload: st.Workload, Container: st.Container,
			Hours: hours, Enough: enough, Replicas: 1,
			CPUPercentile: st.CPUPct, CPUMax: st.CPUMax, MemoryPeak: st.MemPeak,
			CPURequestCores: -1, MemoryRequestBytes: -1, SuggestCPUCores: -1, SuggestMemoryBytes: -1,
		}
		key := st.Namespace + "/" + st.Kind + "/" + st.Workload
		wl, ok := workloads[key]
		if !ok {
			wl = &workload{}
			workloads[key] = wl
			if gvr, known := usage.WorkloadResources[st.Kind]; known {
				row, data, err := s.Store.LiveObject(ctx, gvr.GroupResource(), st.Namespace, st.Workload)
				if err != nil {
					s.fail(w, err)
					return
				}
				if row != nil && json.Unmarshal(data, &wl.obj) == nil {
					wl.uid = row.UID
				}
			}
		}
		c.UID = wl.uid
		if wl.obj != nil {
			c.ContainerResources = usage.ContainerResourcesOf(wl.obj, st.Container)
			c.Replicas = usage.Replicas(st.Kind, wl.obj)
		}
		if q, ok := usage.Quantity(c.CPURequest); ok {
			c.CPURequestCores = q.AsApproximateFloat64()
		}
		if q, ok := usage.Quantity(c.MemoryRequest); ok {
			c.MemoryRequestBytes = q.AsApproximateFloat64()
		}
		if enough {
			c.SuggestCPU, c.SuggestMemory = st.SuggestCPU.String(), st.SuggestMemory.String()
			c.SuggestCPUCores, c.SuggestMemoryBytes = st.SuggestCPU.AsApproximateFloat64(), st.SuggestMemory.AsApproximateFloat64()
			if q, ok := usage.Quantity(c.CPULimit); ok && st.SuggestCPU.Cmp(q) > 0 {
				c.AboveLimit = true
			}
			if q, ok := usage.Quantity(c.MemoryLimit); ok && st.SuggestMemory.Cmp(q) > 0 {
				c.AboveLimit = true
			}
			if !c.AboveLimit && st.Kind != "Pod" && wl.obj != nil {
				c.Command = fmt.Sprintf("kubectl -n %s set resources %s/%s -c %s --requests=cpu=%s,memory=%s",
					st.Namespace, lowerKind(st.Kind), st.Workload, st.Container, c.SuggestCPU, c.SuggestMemory)
			}
		}
		result = append(result, c)
	}
	s.writeJSON(w, map[string]any{"since": since, "minHours": minHours, "containers": result})
}

func lowerKind(kind string) string {
	if gvr, ok := usage.WorkloadResources[kind]; ok {
		if gvr.Group == "" || gvr.Group == "apps" || gvr.Group == "batch" {
			return gvr.Resource
		}
		return gvr.Resource + "." + gvr.Group
	}
	return kind
}

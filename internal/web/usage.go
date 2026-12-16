package web

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/guettli/konmon/internal/store"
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
	// Hours with samples; Enough: enough of them for a suggestion. For
	// Jobs and CronJobs SpanHours, from the first to the last run, counts.
	Hours     float64 `json:"hours"`
	SpanHours float64 `json:"spanHours,omitempty"`
	Batch     bool    `json:"batch,omitempty"`
	Enough    bool    `json:"enough"`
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
	// Limits as numbers; -1 if unset.
	CPULimitCores    float64 `json:"cpuLimitCores"`
	MemoryLimitBytes float64 `json:"memoryLimitBytes"`
	// AboveLimit: a suggested request is above the container's limit.
	AboveLimit bool `json:"aboveLimit,omitempty"`
	// RequestFromLimit: the request is unset, Kubernetes uses the limit.
	RequestFromLimit bool `json:"requestFromLimit,omitempty"`
	// Command sets the suggested requests; "" without a suggestion, above
	// the limit, or for a kind kubectl cannot change (Pod, Job, Rollout).
	Command string `json:"command,omitempty"`
	// Template: the workload whose pod template holds the container, if
	// not the workload itself (a Rollout with workloadRef).
	Template string `json:"template,omitempty"`
	// Spark (with ?spark=1): the use over the window in sparkBins steps,
	// CPU the average (millicores), memory the highest (MiB); -1: no data.
	// Whole numbers: 4000 containers would be MBs of long floats.
	Spark *Spark `json:"spark,omitempty"`
}

// Spark is a small series of the use of a container.
type Spark struct {
	CPU    []int64 `json:"cpu"`
	Memory []int64 `json:"memory"`
}

// sparkBins is the most points of a Spark: 4 hours each over 7 days.
const sparkBins = 42

// sparks: per container (namespace/kind/workload/container) the Spark of
// buckets from since to now.
func sparks(buckets []usage.Bucket, since, now time.Time) map[usage.Key]*Spark {
	type bin struct {
		cpu float64
		n   int
		mem int64
	}
	// At most sparkBins bins, at least an hour each: the buckets are
	// hourly (a shorter bin would leave every other one empty).
	n := min(sparkBins, int(now.Sub(since)/time.Hour))
	if n < 2 {
		return nil
	}
	step := now.Sub(since) / time.Duration(n)
	bins := map[usage.Key][]bin{}
	for _, b := range buckets {
		if b.Samples == 0 {
			continue
		}
		i := int(b.Start.Sub(since) / step)
		if i < 0 || i >= n {
			continue
		}
		bs := bins[b.Key]
		if bs == nil {
			bs = make([]bin, n)
			bins[b.Key] = bs
		}
		bs[i].cpu += b.CPUSum / float64(b.Samples)
		bs[i].n++
		bs[i].mem = max(bs[i].mem, b.MemMax)
	}
	result := make(map[usage.Key]*Spark, len(bins))
	for k, bs := range bins {
		sp := &Spark{CPU: make([]int64, n), Memory: make([]int64, n)}
		for i, b := range bs {
			sp.CPU[i], sp.Memory[i] = -1, -1
			if b.n > 0 {
				sp.CPU[i], sp.Memory[i] = int64(math.Round(b.cpu/float64(b.n)*1000)), int64(math.Ceil(float64(b.mem)/(1<<20)))
			}
		}
		result[k] = sp
	}
	return result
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
	if errors.Is(err, store.ErrNoUsage) {
		buckets, err = nil, nil
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	type workload struct {
		uid string
		obj map[string]any
		// template: the object with the pod template, obj unless a
		// Rollout refers to a Deployment.
		template     map[string]any
		templateName string
	}
	workloads := map[string]*workload{}
	var sparkOf map[usage.Key]*Spark
	if v.Get("spark") == "1" {
		sparkOf = sparks(buckets, since, now)
	}
	result := []ContainerUsage{}
	for _, st := range usage.Summarize(buckets, usage.Rule{CPUPercentile: 95, MemoryHeadroom: 0.15}) {
		hours := float64(st.Buckets)
		enough := hours >= minHours
		span := 0.0
		if usage.Batch(st.Kind) {
			span = (st.Last.Sub(st.First) + time.Hour).Hours()
			enough = span >= minHours
		}
		c := ContainerUsage{
			Namespace: st.Namespace, Kind: st.Kind, Workload: st.Workload, Container: st.Container,
			Hours: hours, SpanHours: span, Batch: usage.Batch(st.Kind), Enough: enough, Replicas: 1,
			CPUPercentile: st.CPUPct, CPUMax: st.CPUMax, MemoryPeak: st.MemPeak,
			CPURequestCores: -1, MemoryRequestBytes: -1, SuggestCPUCores: -1, SuggestMemoryBytes: -1,
			CPULimitCores: -1, MemoryLimitBytes: -1,
			Spark: sparkOf[st.Key],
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
					wl.template = wl.obj
				}
				if ref, ok := workloadRef(st.Kind, wl.obj); ok {
					_, data, err := s.Store.LiveObject(ctx, usage.WorkloadResources["Deployment"].GroupResource(), st.Namespace, ref)
					if err != nil {
						s.fail(w, err)
						return
					}
					wl.template, wl.templateName = nil, "Deployment/"+ref
					if data != nil {
						_ = json.Unmarshal(data, &wl.template)
					}
				}
			}
		}
		c.UID, c.Template = wl.uid, wl.templateName
		if wl.template != nil {
			c.ContainerResources = usage.ContainerResourcesOf(wl.template, st.Container)
		}
		if wl.obj != nil {
			c.Replicas = usage.Replicas(st.Kind, wl.obj)
		}
		// Without a request Kubernetes uses the limit.
		cpuReq, memReq := c.CPURequest, c.MemoryRequest
		if cpuReq == "" && c.CPULimit != "" {
			cpuReq, c.RequestFromLimit = c.CPULimit, true
		}
		if memReq == "" && c.MemoryLimit != "" {
			memReq, c.RequestFromLimit = c.MemoryLimit, true
		}
		if q, ok := usage.Quantity(c.CPULimit); ok {
			c.CPULimitCores = q.AsApproximateFloat64()
		}
		if q, ok := usage.Quantity(c.MemoryLimit); ok {
			c.MemoryLimitBytes = q.AsApproximateFloat64()
		}
		if q, ok := usage.Quantity(cpuReq); ok {
			c.CPURequestCores = q.AsApproximateFloat64()
		}
		if q, ok := usage.Quantity(memReq); ok {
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
			if !c.AboveLimit && wl.obj != nil {
				c.Command = usage.SetResourcesCommand(st.Namespace, st.Kind, st.Workload, st.Container, c.SuggestCPU, c.SuggestMemory)
			}
		}
		result = append(result, c)
	}
	s.writeJSON(w, map[string]any{"since": since, "minHours": minHours, "containers": result})
}

// workloadRef returns the Deployment a Rollout takes its pod template
// from (spec.workloadRef).
func workloadRef(kind string, obj map[string]any) (string, bool) {
	if kind != "Rollout" || obj == nil {
		return "", false
	}
	spec, _ := obj["spec"].(map[string]any)
	ref, _ := spec["workloadRef"].(map[string]any)
	name, _ := ref["name"].(string)
	if ref["kind"] != "Deployment" || name == "" {
		return "", false
	}
	return name, true
}

// UsagePoint is the use of a container in one hour: the average and the
// highest CPU (cores) and the highest memory (bytes) of its Pods.
type UsagePoint struct {
	Start   time.Time `json:"start"`
	Samples int64     `json:"samples"`
	CPUAvg  float64   `json:"cpuAvg"`
	CPUMax  float64   `json:"cpuMax"`
	MemMax  int64     `json:"memMax"`
}

// usageSeries serves the hourly use of one container of a workload:
// ?namespace=, ?kind=, ?workload=, ?container=, ?since= (default 168h).
func (s *Server) usageSeries(w http.ResponseWriter, r *http.Request) {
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
	ns, kind, workload, container := v.Get("namespace"), v.Get("kind"), v.Get("workload"), v.Get("container")
	if ns == "" || kind == "" || workload == "" || container == "" {
		http.Error(w, "namespace, kind, workload and container are needed", http.StatusBadRequest)
		return
	}
	buckets, err := s.Store.Usage(r.Context(), since, ns)
	if errors.Is(err, store.ErrNoUsage) {
		buckets, err = nil, nil
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	points := []UsagePoint{}
	for _, b := range buckets {
		if b.Kind != kind || b.Workload != workload || b.Container != container || b.Samples == 0 {
			continue
		}
		points = append(points, UsagePoint{
			Start: b.Start, Samples: b.Samples, CPUAvg: b.CPUSum / float64(b.Samples), CPUMax: b.CPUMax, MemMax: b.MemMax,
		})
	}
	slices.SortFunc(points, func(a, b UsagePoint) int { return a.Start.Compare(b.Start) })
	s.writeJSON(w, points)
}

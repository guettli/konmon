package web

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/guettli/konmon/internal/store"
)

// WorkloadStatus is the state of a Deployment, StatefulSet or DaemonSet
// in one line: how many Pods are wanted, ready, updated, available.
type WorkloadStatus struct {
	Desired   int32 `json:"desired"`
	Ready     int32 `json:"ready"`
	Updated   int32 `json:"updated"`
	Available int32 `json:"available"`
	// Stale: the controller has not seen the newest spec yet
	// (observedGeneration < generation): the numbers are of the old one.
	Stale bool `json:"stale,omitempty"`
	// Problems: conditions which are not as they should be, e.g.
	// "Progressing=False ProgressDeadlineExceeded: ...".
	Problems []string `json:"problems,omitempty"`
	// Phase and Step of an Argo Rollout (Healthy, Progressing, Paused,
	// Degraded; the canary step "2/5").
	Phase string `json:"phase,omitempty"`
	Step  string `json:"step,omitempty"`
}

// ContainerInfo is one container of a Pod, like kubectl describe shows it.
type ContainerInfo struct {
	Name string `json:"name"`
	// Type: init, sidecar (an init container which keeps running) or
	// container.
	Type     string `json:"type"`
	Image    string `json:"image"`
	Ready    bool   `json:"ready"`
	Restarts int32  `json:"restarts"`
	// State now: "running", "waiting: CrashLoopBackOff", "terminated:
	// Completed (exit 0)"; Since: when it entered it.
	State string `json:"state"`
	// Problem: the state is not as it should be: waiting for a bad reason
	// (not ContainerCreating or PodInitializing), terminated with an exit
	// code other than 0, a sidecar terminated.
	Problem bool      `json:"problem,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	// Last: the last termination (reason, exit code) and when.
	Last   string    `json:"last,omitempty"`
	LastAt time.Time `json:"lastAt,omitzero"`
	// Requests and limits as in the spec ("" if none).
	CPURequest    string `json:"cpuRequest,omitempty"`
	MemoryRequest string `json:"memoryRequest,omitempty"`
	CPULimit      string `json:"cpuLimit,omitempty"`
	MemoryLimit   string `json:"memoryLimit,omitempty"`
}

// workloadStatus summarizes a stored Deployment, StatefulSet or DaemonSet;
// nil for other kinds.
func workloadStatus(resource string, data []byte) *WorkloadStatus {
	var obj struct {
		Metadata struct {
			Generation int64 `json:"generation"`
		} `json:"metadata"`
		Spec struct {
			Replicas *int32 `json:"replicas"`
			Strategy struct {
				Canary *struct {
					Steps []json.RawMessage `json:"steps"`
				} `json:"canary"`
			} `json:"strategy"`
		} `json:"spec"`
		Status struct {
			// A number, but a string in an Argo Rollout.
			ObservedGeneration json.RawMessage `json:"observedGeneration"`
			Replicas           int32           `json:"replicas"`
			ReadyReplicas      int32           `json:"readyReplicas"`
			UpdatedReplicas    int32           `json:"updatedReplicas"`
			AvailableReplicas  int32           `json:"availableReplicas"`
			// DaemonSet
			DesiredNumberScheduled int32 `json:"desiredNumberScheduled"`
			NumberReady            int32 `json:"numberReady"`
			UpdatedNumberScheduled int32 `json:"updatedNumberScheduled"`
			NumberAvailable        int32 `json:"numberAvailable"`
			// Argo Rollout
			Phase            string `json:"phase"`
			Message          string `json:"message"`
			CurrentStepIndex *int32 `json:"currentStepIndex"`
			Abort            bool   `json:"abort"`
			Conditions       []struct {
				Type    string `json:"type"`
				Status  string `json:"status"`
				Reason  string `json:"reason"`
				Message string `json:"message"`
			} `json:"conditions"`
		} `json:"status"`
	}
	if json.Unmarshal(data, &obj) != nil {
		return nil
	}
	st := obj.Status
	observed, _ := strconv.ParseInt(strings.Trim(string(st.ObservedGeneration), `"`), 10, 64)
	ws := &WorkloadStatus{Stale: observed < obj.Metadata.Generation}
	switch resource {
	case "deployments.apps", "statefulsets.apps":
		ws.Desired = 1
		if obj.Spec.Replicas != nil {
			ws.Desired = *obj.Spec.Replicas
		}
		ws.Ready, ws.Updated, ws.Available = st.ReadyReplicas, st.UpdatedReplicas, st.AvailableReplicas
	case "daemonsets.apps":
		ws.Desired, ws.Ready, ws.Updated, ws.Available = st.DesiredNumberScheduled, st.NumberReady, st.UpdatedNumberScheduled, st.NumberAvailable
	case "rollouts.argoproj.io":
		ws.Desired = 1
		if obj.Spec.Replicas != nil {
			ws.Desired = *obj.Spec.Replicas
		}
		ws.Ready, ws.Updated, ws.Available = st.ReadyReplicas, st.UpdatedReplicas, st.AvailableReplicas
		ws.Phase = st.Phase
		if c := obj.Spec.Strategy.Canary; c != nil && len(c.Steps) > 0 && st.CurrentStepIndex != nil {
			// The index counts from 0; equal to the steps: all done.
			n := int32(len(c.Steps)) //nolint:gosec // a few steps
			if i := *st.CurrentStepIndex; i >= n {
				ws.Step = "all " + itoa(n) + " done"
			} else {
				ws.Step = itoa(i+1) + " of " + itoa(n)
			}
		}
		withMessage := func(s string) string {
			if st.Message != "" {
				s += ": " + st.Message
			}
			return s
		}
		if st.Abort {
			ws.Problems = append(ws.Problems, withMessage("aborted"))
		} else if st.Phase == "Degraded" {
			ws.Problems = append(ws.Problems, withMessage("Degraded"))
		}
	default:
		return nil
	}
	for _, c := range st.Conditions {
		// Healthy: Available and Progressing True; ReplicaFailure False.
		// A paused Deployment is Progressing=Unknown on purpose.
		paused := c.Reason == "DeploymentPaused" || c.Reason == "RolloutPaused"
		bad := (c.Type == "ReplicaFailure" && c.Status == "True") ||
			((c.Type == "Available" || c.Type == "Progressing") && c.Status != "True" && !paused)
		if bad {
			p := c.Type + "=" + c.Status
			if c.Reason != "" {
				p += " " + c.Reason
			}
			if c.Message != "" {
				p += ": " + c.Message
			}
			ws.Problems = append(ws.Problems, p)
		}
	}
	return ws
}

// podContainers lists the containers of a stored Pod with their state.
func podContainers(data []byte) []ContainerInfo {
	var p corev1.Pod
	if json.Unmarshal(data, &p) != nil {
		return nil
	}
	statusOf := map[string]corev1.ContainerStatus{}
	for _, cs := range p.Status.InitContainerStatuses {
		statusOf["init/"+cs.Name] = cs
	}
	for _, cs := range p.Status.ContainerStatuses {
		statusOf["main/"+cs.Name] = cs
	}
	var result []ContainerInfo
	add := func(c *corev1.Container, typ, key string) {
		ci := ContainerInfo{Name: c.Name, Type: typ, Image: c.Image, State: "not started"}
		if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
			ci.CPURequest = q.String()
		}
		if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
			ci.MemoryRequest = q.String()
		}
		if q, ok := c.Resources.Limits[corev1.ResourceCPU]; ok {
			ci.CPULimit = q.String()
		}
		if q, ok := c.Resources.Limits[corev1.ResourceMemory]; ok {
			ci.MemoryLimit = q.String()
		}
		if cs, ok := statusOf[key]; ok {
			ci.Ready, ci.Restarts = cs.Ready, cs.RestartCount
			switch s := cs.State; {
			case s.Running != nil:
				ci.State, ci.Since = "running", s.Running.StartedAt.Time
			case s.Waiting != nil:
				ci.Problem = s.Waiting.Reason != "" && s.Waiting.Reason != "ContainerCreating" && s.Waiting.Reason != "PodInitializing"
				ci.State = "waiting"
				if s.Waiting.Reason != "" {
					ci.State += ": " + s.Waiting.Reason
				}
			case s.Terminated != nil:
				ci.State, ci.Since = "terminated: "+termination(s.Terminated), s.Terminated.FinishedAt.Time
				ci.Problem = s.Terminated.ExitCode != 0 || typ == "sidecar"
			}
			if t := cs.LastTerminationState.Terminated; t != nil {
				ci.Last, ci.LastAt = termination(t), t.FinishedAt.Time
			}
		}
		result = append(result, ci)
	}
	for i := range p.Spec.InitContainers {
		c := &p.Spec.InitContainers[i]
		typ := "init"
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			typ = "sidecar"
		}
		add(c, typ, "init/"+c.Name)
	}
	for i := range p.Spec.Containers {
		add(&p.Spec.Containers[i], "container", "main/"+p.Spec.Containers[i].Name)
	}
	return result
}

// termination: "OOMKilled (exit 137)", "Completed (exit 0)".
func termination(t *corev1.ContainerStateTerminated) string {
	reason := t.Reason
	if reason == "" {
		reason = "terminated"
	}
	return reason + " (exit " + itoa(t.ExitCode) + ")"
}

// AutoscalerStatus is the state of a HorizontalPodAutoscaler.
type AutoscalerStatus struct {
	Target  string `json:"target"`
	Current int32  `json:"current"`
	Desired int32  `json:"desired"`
	Min     int32  `json:"min"`
	Max     int32  `json:"max"`
	// AtMax: it wants as many as it may: more load gets no more Pods.
	AtMax bool `json:"atMax,omitempty"`
	// Metrics: each "cpu 85% of 70%", "packets 1200 of 1k".
	Metrics []string `json:"metrics,omitempty"`
}

// autoscalerStatus summarizes a stored autoscaling/v2 HPA; nil for
// others.
func autoscalerStatus(resource string, data []byte) *AutoscalerStatus {
	if resource != "horizontalpodautoscalers.autoscaling" {
		return nil
	}
	type target struct {
		Type               string `json:"type"`
		AverageUtilization *int32 `json:"averageUtilization"`
		AverageValue       string `json:"averageValue"`
		Value              string `json:"value"`
	}
	type metricID struct {
		Name string `json:"name"`
	}
	// The metric of one entry: resource, containerResource, pods, object,
	// external — each with a name (or metric.name) and a target/current.
	type metric struct {
		Type     string `json:"type"`
		Resource *struct {
			Name    string `json:"name"`
			Target  target `json:"target"`
			Current target `json:"current"`
		} `json:"resource"`
		ContainerResource *struct {
			Name    string `json:"name"`
			Target  target `json:"target"`
			Current target `json:"current"`
		} `json:"containerResource"`
		Pods *struct {
			Metric  metricID `json:"metric"`
			Target  target   `json:"target"`
			Current target   `json:"current"`
		} `json:"pods"`
		Object *struct {
			Metric  metricID `json:"metric"`
			Target  target   `json:"target"`
			Current target   `json:"current"`
		} `json:"object"`
		External *struct {
			Metric  metricID `json:"metric"`
			Target  target   `json:"target"`
			Current target   `json:"current"`
		} `json:"external"`
	}
	var obj struct {
		Spec struct {
			ScaleTargetRef struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"scaleTargetRef"`
			MinReplicas *int32   `json:"minReplicas"`
			MaxReplicas int32    `json:"maxReplicas"`
			Metrics     []metric `json:"metrics"`
		} `json:"spec"`
		Status struct {
			CurrentReplicas int32    `json:"currentReplicas"`
			DesiredReplicas int32    `json:"desiredReplicas"`
			CurrentMetrics  []metric `json:"currentMetrics"`
		} `json:"status"`
	}
	if json.Unmarshal(data, &obj) != nil {
		return nil
	}
	hs := &AutoscalerStatus{
		Target:  obj.Spec.ScaleTargetRef.Kind + "/" + obj.Spec.ScaleTargetRef.Name,
		Current: obj.Status.CurrentReplicas, Desired: obj.Status.DesiredReplicas,
		Min: 1, Max: obj.Spec.MaxReplicas,
	}
	if obj.Spec.MinReplicas != nil {
		hs.Min = *obj.Spec.MinReplicas
	}
	hs.AtMax = hs.Max > 0 && hs.Desired >= hs.Max
	// name and target of a metric; current from the status entry of the
	// same type and name.
	describe := func(m metric) (string, target, target) {
		switch {
		case m.Resource != nil:
			return m.Resource.Name, m.Resource.Target, m.Resource.Current
		case m.ContainerResource != nil:
			return m.ContainerResource.Name, m.ContainerResource.Target, m.ContainerResource.Current
		case m.Pods != nil:
			return m.Pods.Metric.Name, m.Pods.Target, m.Pods.Current
		case m.Object != nil:
			return m.Object.Metric.Name, m.Object.Target, m.Object.Current
		case m.External != nil:
			return m.External.Metric.Name, m.External.Target, m.External.Current
		}
		return m.Type, target{}, target{}
	}
	value := func(t target) string {
		switch {
		case t.AverageUtilization != nil:
			return itoa(*t.AverageUtilization) + "%"
		case t.AverageValue != "":
			return t.AverageValue
		case t.Value != "":
			return t.Value
		}
		return "?"
	}
	for _, m := range obj.Spec.Metrics {
		name, want, _ := describe(m)
		now := "?"
		for _, c := range obj.Status.CurrentMetrics {
			if n, _, cur := describe(c); c.Type == m.Type && n == name {
				now = value(cur)
			}
		}
		hs.Metrics = append(hs.Metrics, name+" "+now+" of "+value(want))
	}
	return hs
}

// JobStatus is the state of a Job or CronJob in one line.
type JobStatus struct {
	// Job: Pods running, succeeded and failed, of Completions.
	Active      int32 `json:"active"`
	Succeeded   int32 `json:"succeeded"`
	Failed      int32 `json:"failed"`
	Completions int32 `json:"completions,omitempty"`
	// Done: "Complete" or "Failed" with the reason ("" while it runs).
	Done string `json:"done,omitempty"`
	// CronJob: the schedule, suspended, when it last started a Job and
	// when one last succeeded.
	Schedule       string    `json:"schedule,omitempty"`
	Suspended      bool      `json:"suspended,omitempty"`
	LastSchedule   time.Time `json:"lastSchedule,omitzero"`
	LastSuccessful time.Time `json:"lastSuccessful,omitzero"`
}

// jobStatus summarizes a stored Job or CronJob; nil for other kinds.
func jobStatus(resource string, data []byte) *JobStatus {
	var obj struct {
		Spec struct {
			Completions *int32 `json:"completions"`
			Schedule    string `json:"schedule"`
			Suspend     *bool  `json:"suspend"`
		} `json:"spec"`
		Status struct {
			Active             json.RawMessage `json:"active"`
			Succeeded          int32           `json:"succeeded"`
			Failed             int32           `json:"failed"`
			LastScheduleTime   time.Time       `json:"lastScheduleTime"`
			LastSuccessfulTime time.Time       `json:"lastSuccessfulTime"`
			Conditions         []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
				Reason string `json:"reason"`
			} `json:"conditions"`
		} `json:"status"`
	}
	if json.Unmarshal(data, &obj) != nil {
		return nil
	}
	js := &JobStatus{Suspended: obj.Spec.Suspend != nil && *obj.Spec.Suspend}
	switch resource {
	case "jobs.batch":
		// status.active of a Job is a number.
		_ = json.Unmarshal(obj.Status.Active, &js.Active)
		js.Succeeded, js.Failed = obj.Status.Succeeded, obj.Status.Failed
		if obj.Spec.Completions != nil {
			js.Completions = *obj.Spec.Completions
		}
		// Since 1.30 SuccessCriteriaMet and FailureTarget come first,
		// Complete and Failed once the Pods have terminated.
		final := map[string]string{"Complete": "Complete", "Failed": "Failed", "SuccessCriteriaMet": "Complete", "FailureTarget": "Failed"}
		for _, c := range obj.Status.Conditions {
			if word, ok := final[c.Type]; ok && c.Status == "True" && (js.Done == "" || c.Type == "Complete" || c.Type == "Failed") {
				js.Done = word
				if c.Reason != "" {
					js.Done += " (" + c.Reason + ")"
				}
			}
		}
	case "cronjobs.batch":
		// status.active of a CronJob is a list of Jobs.
		var active []json.RawMessage
		_ = json.Unmarshal(obj.Status.Active, &active)
		js.Active = int32(len(active)) //nolint:gosec // a handful of Jobs
		js.Schedule = obj.Spec.Schedule
		js.LastSchedule, js.LastSuccessful = obj.Status.LastScheduleTime, obj.Status.LastSuccessfulTime
	default:
		return nil
	}
	return js
}

// IngressRule is one path of an Ingress and the Service it sends to.
type IngressRule struct {
	Host    string `json:"host"`
	Path    string `json:"path"`
	Service string `json:"service,omitempty"`
	Port    string `json:"port,omitempty"`
	// ServiceUID: the stored Service (for a link); Problem: what is wrong
	// with the backend ("no Service web", "web has no port 8080").
	ServiceUID string `json:"serviceUid,omitempty"`
	Problem    string `json:"problem,omitempty"`
	// Resource: a backend which is no Service (kind/name).
	Resource string `json:"resource,omitempty"`
}

// ingressRules lists the rules of a stored Ingress (the default backend
// as host "*", path "default") with their Services checked against the
// stored Services of the namespace.
func (s *Server) ingressRules(ctx context.Context, namespace string, data []byte) ([]IngressRule, error) {
	var ing networkingv1.Ingress
	_ = json.Unmarshal(data, &ing)
	type svcInfo struct {
		uid          string
		externalName bool
		ports        []corev1.ServicePort
	}
	services := map[string]svcInfo{}
	err := s.Store.LiveObjectsIn(ctx, schema.GroupResource{Resource: "services"}, namespace, func(row store.ObjectRow, data []byte) error {
		var svc corev1.Service
		_ = json.Unmarshal(data, &svc)
		services[row.Name] = svcInfo{uid: row.UID, externalName: svc.Spec.Type == corev1.ServiceTypeExternalName, ports: svc.Spec.Ports}
		return nil
	})
	if err != nil {
		return nil, err
	}
	rule := func(host, path string, b *networkingv1.IngressBackend) IngressRule {
		r := IngressRule{Host: host, Path: path}
		switch {
		case b == nil:
			r.Problem = "no backend"
		case b.Resource != nil:
			r.Resource = b.Resource.Kind + "/" + b.Resource.Name
		case b.Service != nil:
			r.Service = b.Service.Name
			switch {
			case b.Service.Port.Name != "":
				r.Port = b.Service.Port.Name
			case b.Service.Port.Number != 0:
				r.Port = strconv.Itoa(int(b.Service.Port.Number))
			}
			svc, ok := services[b.Service.Name]
			if !ok {
				// No Service stored in the namespace: maybe none are
				// stored (RBAC), nothing to judge.
				if len(services) > 0 {
					r.Problem = "no Service " + b.Service.Name
				}
				break
			}
			r.ServiceUID = svc.uid
			if r.Port == "" {
				r.Problem = "no port name or number"
				break
			}
			// An ExternalName Service has no ports to check (like the
			// ingress-backend-missing check).
			if svc.externalName {
				break
			}
			found := slices.ContainsFunc(svc.ports, func(p corev1.ServicePort) bool {
				return (b.Service.Port.Name != "" && p.Name == b.Service.Port.Name) ||
					(b.Service.Port.Name == "" && p.Port == b.Service.Port.Number)
			})
			if !found {
				r.Problem = b.Service.Name + " has no port " + r.Port
			}
		}
		return r
	}
	result := []IngressRule{}
	if ing.Spec.DefaultBackend != nil {
		result = append(result, rule("*", "default", ing.Spec.DefaultBackend))
	}
	for _, rl := range ing.Spec.Rules {
		host := rl.Host
		if host == "" {
			host = "*"
		}
		if rl.HTTP == nil {
			continue
		}
		for _, p := range rl.HTTP.Paths {
			path := p.Path
			if path == "" {
				path = "/"
			}
			result = append(result, rule(host, path, &p.Backend))
		}
	}
	return result, nil
}

// ServicePort is one port of a Service and where it lands in its Pods.
type ServicePort struct {
	Name       string `json:"name,omitempty"`
	Port       int32  `json:"port"`
	Protocol   string `json:"protocol"`
	TargetPort string `json:"targetPort"`
	// Lands: the container ports it reaches, "8080 (app) on 3 Pods"; for
	// a number no container declares, just the number (it works anyway).
	Lands []string `json:"lands,omitempty"`
	// Missing: a named targetPort which none of the Pods has (like the
	// service-target-port-missing check).
	Missing bool `json:"missing,omitempty"`
}

// ServicePorts is the port summary of a Service with a selector.
type ServicePorts struct {
	Pods  int           `json:"pods"`
	Ports []ServicePort `json:"ports"`
}

// servicePorts maps the ports of a stored Service to the container ports
// of the running Pods its selector matches; nil for ExternalName Services
// and those without a selector.
func (s *Server) servicePorts(ctx context.Context, namespace string, data []byte) (*ServicePorts, error) {
	// Not decodable: no selector, nothing to show.
	var svc corev1.Service
	_ = json.Unmarshal(data, &svc)
	if svc.Spec.Type == corev1.ServiceTypeExternalName || len(svc.Spec.Selector) == 0 {
		return nil, nil
	}
	selector := labels.SelectorFromSet(svc.Spec.Selector)
	var pods []corev1.Pod
	err := s.Store.LiveObjectsIn(ctx, podResource, namespace, func(_ store.ObjectRow, data []byte) error {
		// Not decodable: no labels, no match.
		var p corev1.Pod
		_ = json.Unmarshal(data, &p)
		if !selector.Matches(labels.Set(p.Labels)) || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			return nil
		}
		pods = append(pods, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := &ServicePorts{Pods: len(pods), Ports: []ServicePort{}}
	for _, sp := range svc.Spec.Ports {
		protocol := string(sp.Protocol)
		if protocol == "" {
			protocol = "TCP"
		}
		target := sp.TargetPort
		if target.Type == intstr.Int && target.IntVal == 0 {
			target = intstr.FromInt32(sp.Port) // unset: the port itself
		}
		row := ServicePort{Name: sp.Name, Port: sp.Port, Protocol: protocol, TargetPort: target.String()}
		lands := map[string]int{}
		for i := range pods {
			if where := landing(&pods[i], target, protocol); where != "" {
				lands[where]++
			}
		}
		for _, where := range slices.Sorted(maps.Keys(lands)) {
			row.Lands = append(row.Lands, fmt.Sprintf("%s on %d of %d Pods", where, lands[where], len(pods)))
		}
		row.Missing = target.Type == intstr.String && len(pods) > 0 && len(lands) == 0
		result.Ports = append(result.Ports, row)
	}
	return result, nil
}

// landing: the container port of a Pod a Service targetPort reaches,
// "8080 (app/http)"; for a number no container declares just the number;
// "" for a name the Pod does not have. Sidecars count (like the check).
func landing(p *corev1.Pod, target intstr.IntOrString, protocol string) string {
	containers := slices.Clone(p.Spec.Containers)
	for _, c := range p.Spec.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			containers = append(containers, c)
		}
	}
	for _, c := range containers {
		for _, cp := range c.Ports {
			cpProtocol := string(cp.Protocol)
			if cpProtocol == "" {
				cpProtocol = "TCP"
			}
			if cpProtocol != protocol {
				continue
			}
			if (target.Type == intstr.String && cp.Name == target.StrVal) || (target.Type == intstr.Int && cp.ContainerPort == target.IntVal) {
				label := c.Name
				if cp.Name != "" {
					label += "/" + cp.Name
				}
				return fmt.Sprintf("%d (%s)", cp.ContainerPort, label)
			}
		}
	}
	if target.Type == intstr.Int {
		return fmt.Sprintf("%d (not declared)", target.IntVal)
	}
	return ""
}

// VolumeClaim is the state of a PersistentVolumeClaim or PersistentVolume.
type VolumeClaim struct {
	Phase        string   `json:"phase"`
	StorageClass string   `json:"storageClass,omitempty"`
	AccessModes  []string `json:"accessModes,omitempty"`
	// Requested (PVC) and Capacity (as bound, or of the PV).
	Requested string `json:"requested,omitempty"`
	Capacity  string `json:"capacity,omitempty"`
	// Other: the bound PV of a PVC, or the claim of a PV
	// ("namespace/name"), with its UID if stored.
	Other    string `json:"other,omitempty"`
	OtherUID string `json:"otherUid,omitempty"`
	// ReclaimPolicy of a PV.
	ReclaimPolicy string `json:"reclaimPolicy,omitempty"`
	// NoClass: storageClassName "" (no class, static binding), unlike an
	// unset one (the default class).
	NoClass bool `json:"noClass,omitempty"`
	// Resizing: a resize of the PVC is in progress.
	Resizing bool `json:"resizing,omitempty"`
	// StaleClaim: the PV's claim is of another UID (the PVC was re-created).
	StaleClaim bool `json:"staleClaim,omitempty"`
}

// volumeClaim summarizes a stored PVC or PV; nil for others.
func (s *Server) volumeClaim(ctx context.Context, resource string, data []byte) (*VolumeClaim, error) {
	switch resource {
	case "persistentvolumeclaims":
		var pvc corev1.PersistentVolumeClaim
		_ = json.Unmarshal(data, &pvc)
		vc := &VolumeClaim{Phase: string(pvc.Status.Phase), Other: pvc.Spec.VolumeName}
		if c := pvc.Spec.StorageClassName; c != nil {
			vc.StorageClass, vc.NoClass = *c, *c == ""
		}
		for _, c := range pvc.Status.Conditions {
			if (c.Type == corev1.PersistentVolumeClaimResizing || c.Type == corev1.PersistentVolumeClaimFileSystemResizePending) && c.Status == corev1.ConditionTrue {
				vc.Resizing = true
			}
		}
		for _, m := range pvc.Spec.AccessModes {
			vc.AccessModes = append(vc.AccessModes, string(m))
		}
		if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			vc.Requested = q.String()
		}
		if q, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok {
			vc.Capacity = q.String()
		}
		if vc.Other != "" {
			row, _, err := s.Store.LiveObject(ctx, pvResource, "", vc.Other)
			if err != nil {
				return nil, err
			}
			if row != nil {
				vc.OtherUID = row.UID
			}
		}
		return vc, nil
	case "persistentvolumes":
		var pv corev1.PersistentVolume
		_ = json.Unmarshal(data, &pv)
		vc := &VolumeClaim{
			Phase: string(pv.Status.Phase), StorageClass: pv.Spec.StorageClassName,
			ReclaimPolicy: string(pv.Spec.PersistentVolumeReclaimPolicy),
		}
		for _, m := range pv.Spec.AccessModes {
			vc.AccessModes = append(vc.AccessModes, string(m))
		}
		if q, ok := pv.Spec.Capacity[corev1.ResourceStorage]; ok {
			vc.Capacity = q.String()
		}
		if ref := pv.Spec.ClaimRef; ref != nil {
			vc.Other = ref.Namespace + "/" + ref.Name
			row, _, err := s.Store.LiveObject(ctx, pvcResource, ref.Namespace, ref.Name)
			if err != nil {
				return nil, err
			}
			// The claim of the same UID: a new PVC with the name is not it.
			if row != nil && (ref.UID == "" || string(ref.UID) == row.UID) {
				vc.OtherUID = row.UID
			} else if row != nil {
				vc.StaleClaim = true
			}
		}
		return vc, nil
	}
	return nil, nil
}

// PodInfo is a Pod in one line, like kubectl get pod -o wide.
type PodInfo struct {
	Phase    string    `json:"phase"`
	Node     string    `json:"node,omitempty"`
	NodeUID  string    `json:"nodeUid,omitempty"`
	IP       string    `json:"ip,omitempty"`
	QOSClass string    `json:"qosClass,omitempty"`
	Priority string    `json:"priority,omitempty"`
	Started  time.Time `json:"started,omitzero"`
	// Reason and Message of the Pod status (Evicted: "The node was low on
	// resource: memory").
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// Terminating: when its deletion was requested (kubectl shows
	// Terminating); stuck there for long is worth a look.
	Terminating time.Time `json:"terminating,omitzero"`
}

// podInfo summarizes a stored Pod.
func (s *Server) podInfo(ctx context.Context, data []byte) (*PodInfo, error) {
	var p corev1.Pod
	_ = json.Unmarshal(data, &p)
	pi := &PodInfo{
		Phase: string(p.Status.Phase), Node: p.Spec.NodeName, IP: p.Status.PodIP, QOSClass: string(p.Status.QOSClass),
		Priority: p.Spec.PriorityClassName, Reason: p.Status.Reason, Message: p.Status.Message,
	}
	if p.Status.StartTime != nil {
		pi.Started = p.Status.StartTime.Time
	}
	if p.DeletionTimestamp != nil {
		pi.Terminating = p.DeletionTimestamp.Time
	}
	if pi.Node != "" {
		row, _, err := s.Store.LiveObject(ctx, nodeResource, "", pi.Node)
		if err != nil {
			return nil, err
		}
		if row != nil {
			pi.NodeUID = row.UID
		}
	}
	return pi, nil
}

// ServiceInfo is a Service in one line: type, cluster IP, external
// addresses.
type ServiceInfo struct {
	Type      string `json:"type"`
	ClusterIP string `json:"clusterIP,omitempty"`
	// External: the load balancer addresses, external IPs, or the name of
	// an ExternalName Service.
	External []string `json:"external,omitempty"`
	// Pending: a LoadBalancer without an address yet.
	Pending         bool   `json:"pending,omitempty"`
	SessionAffinity string `json:"sessionAffinity,omitempty"`
}

// serviceInfo summarizes a stored Service; nil for others.
func serviceInfo(resource string, data []byte) *ServiceInfo {
	if resource != "services" {
		return nil
	}
	var svc corev1.Service
	_ = json.Unmarshal(data, &svc)
	// Dual-stack: both families; "None": headless.
	si := &ServiceInfo{Type: string(svc.Spec.Type), ClusterIP: strings.Join(svc.Spec.ClusterIPs, ", ")}
	if si.ClusterIP == "" {
		si.ClusterIP = svc.Spec.ClusterIP
	}
	if si.Type == "" {
		si.Type = string(corev1.ServiceTypeClusterIP)
	}
	if svc.Spec.SessionAffinity != "" && svc.Spec.SessionAffinity != corev1.ServiceAffinityNone {
		si.SessionAffinity = string(svc.Spec.SessionAffinity)
	}
	for _, ing := range svc.Status.LoadBalancer.Ingress {
		if ing.IP != "" {
			si.External = append(si.External, ing.IP)
		}
		if ing.Hostname != "" {
			si.External = append(si.External, ing.Hostname)
		}
	}
	si.External = append(si.External, svc.Spec.ExternalIPs...)
	if svc.Spec.ExternalName != "" {
		si.External = append(si.External, svc.Spec.ExternalName)
	}
	si.Pending = svc.Spec.Type == corev1.ServiceTypeLoadBalancer && len(svc.Status.LoadBalancer.Ingress) == 0
	return si
}

// DisruptionBudget is the state of a PodDisruptionBudget in one line: how
// many of its Pods are healthy, how many must be, how many may go.
type DisruptionBudget struct {
	Expected           int32  `json:"expected"`
	CurrentHealthy     int32  `json:"currentHealthy"`
	DesiredHealthy     int32  `json:"desiredHealthy"`
	DisruptionsAllowed int32  `json:"disruptionsAllowed"`
	MinAvailable       string `json:"minAvailable,omitempty"`
	MaxUnavailable     string `json:"maxUnavailable,omitempty"`
	// UnhealthyPodEvictionPolicy: AlwaysAllow lets not ready Pods be
	// evicted even when the budget allows no disruption.
	UnhealthyPodEvictionPolicy string `json:"unhealthyPodEvictionPolicy,omitempty"`
	// Stale: the controller has not seen the newest spec yet.
	Stale bool `json:"stale,omitempty"`
	// Problem: the controller cannot compute the budget (the condition
	// DisruptionAllowed False for another reason than InsufficientPods,
	// e.g. SyncFailed for Pods without a scalable controller).
	Problem string `json:"problem,omitempty"`
}

// disruptionBudget summarizes a stored PodDisruptionBudget; nil for
// others.
func disruptionBudget(resource string, data []byte) *DisruptionBudget {
	if resource != pdbResource {
		return nil
	}
	var pdb policyv1.PodDisruptionBudget
	_ = json.Unmarshal(data, &pdb)
	db := &DisruptionBudget{
		Expected:           pdb.Status.ExpectedPods,
		CurrentHealthy:     pdb.Status.CurrentHealthy,
		DesiredHealthy:     pdb.Status.DesiredHealthy,
		DisruptionsAllowed: pdb.Status.DisruptionsAllowed,
		Stale:              pdb.Status.ObservedGeneration < pdb.Generation,
	}
	for _, c := range pdb.Status.Conditions {
		if c.Type == policyv1.DisruptionAllowedCondition && c.Status == metav1.ConditionFalse && c.Reason != policyv1.InsufficientPodsReason {
			db.Problem = strings.TrimSpace(c.Reason + ": " + c.Message)
		}
	}
	if pdb.Spec.MinAvailable != nil {
		db.MinAvailable = pdb.Spec.MinAvailable.String()
	}
	if pdb.Spec.MaxUnavailable != nil {
		db.MaxUnavailable = pdb.Spec.MaxUnavailable.String()
	}
	if pdb.Spec.UnhealthyPodEvictionPolicy != nil {
		db.UnhealthyPodEvictionPolicy = string(*pdb.Spec.UnhealthyPodEvictionPolicy)
	}
	return db
}

// pdbResource is the resource of PodDisruptionBudgets.
const pdbResource = "poddisruptionbudgets.policy"

// netpolResource is the resource of NetworkPolicies.
const netpolResource = "networkpolicies.networking.k8s.io"

// podSelector is the label selector of the Pods a Service,
// PodDisruptionBudget or NetworkPolicy selects, as /api/pods?selector=
// takes it; all: it selects every Pod of its namespace (an empty PDB or
// NetworkPolicy selector); ok false: it selects none, or it is another
// kind.
func podSelector(resource string, data []byte) (selector string, all, ok bool) {
	switch resource {
	case "services":
		var svc corev1.Service
		_ = json.Unmarshal(data, &svc)
		if svc.Spec.Type == corev1.ServiceTypeExternalName || len(svc.Spec.Selector) == 0 {
			return "", false, false
		}
		return labels.SelectorFromSet(svc.Spec.Selector).String(), false, true
	case pdbResource:
		var pdb policyv1.PodDisruptionBudget
		_ = json.Unmarshal(data, &pdb)
		// policy/v1: no selector selects no Pod, an empty one all.
		if pdb.Spec.Selector == nil {
			return "", false, false
		}
		sel, err := metav1.LabelSelectorAsSelector(pdb.Spec.Selector)
		if err != nil {
			return "", false, false
		}
		return sel.String(), sel.Empty(), true
	case netpolResource:
		var np networkingv1.NetworkPolicy
		_ = json.Unmarshal(data, &np)
		// podSelector is required; empty: all Pods of the namespace.
		sel, err := metav1.LabelSelectorAsSelector(&np.Spec.PodSelector)
		if err != nil {
			return "", false, false
		}
		return sel.String(), sel.Empty(), true
	}
	return "", false, false
}

// StatefulClaims is what names the PVCs of a StatefulSet: its
// volumeClaimTemplates, the ordinals of its Pods (Start to
// Start+Replicas-1); PVCs of other ordinals stay after a scale-down.
type StatefulClaims struct {
	Templates []string `json:"templates"`
	Start     int32    `json:"start"`
	Replicas  int32    `json:"replicas"`
}

// statefulClaims: the claim templates of a stored StatefulSet; nil for
// others and StatefulSets without templates.
func statefulClaims(resource string, data []byte) *StatefulClaims {
	if resource != "statefulsets.apps" {
		return nil
	}
	var sts appsv1.StatefulSet
	_ = json.Unmarshal(data, &sts)
	if len(sts.Spec.VolumeClaimTemplates) == 0 {
		return nil
	}
	c := &StatefulClaims{Replicas: 1}
	if sts.Spec.Replicas != nil {
		c.Replicas = *sts.Spec.Replicas
	}
	if sts.Spec.Ordinals != nil {
		c.Start = sts.Spec.Ordinals.Start
	}
	for _, t := range sts.Spec.VolumeClaimTemplates {
		c.Templates = append(c.Templates, t.Name)
	}
	return c
}

package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/usage"
)

// Pod is a stored Pod, like a line of kubectl get pods.
type Pod struct {
	UID       string `json:"uid"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Owner: the workload, "Kind/name" (a Deployment for the Pods of its
	// ReplicaSets, a CronJob for those of its Jobs); "" for a bare Pod.
	Owner string `json:"owner,omitempty"`
	Node  string `json:"node,omitempty"`
	Phase string `json:"phase"`
	// Status: like the STATUS of kubectl (CrashLoopBackOff, Terminating,
	// Completed, ...).
	Status     string `json:"status"`
	Ready      int    `json:"ready"`
	Containers int    `json:"containers"`
	Restarts   int32  `json:"restarts"`
	// LastTermination: why a container last terminated (OOMKilled,
	// Error, ...), with its exit code and time; "" if none did.
	LastTermination  string    `json:"lastTermination,omitempty"`
	LastTerminatedAt time.Time `json:"lastTerminatedAt,omitzero"`
	LastTerminatedBy string    `json:"lastTerminatedContainer,omitempty"`
	// LastTerminatedLimit: the memory limit of that container, for an
	// OOM kill.
	LastTerminatedLimit string `json:"lastTerminatedMemoryLimit,omitempty"`
	// ByReboot: the node rebooted right after the termination: the
	// restart is the reboot's, not the container's fault.
	ByReboot          bool      `json:"byReboot,omitempty"`
	CreatedAt         time.Time `json:"createdAt,omitzero"`
	DeletionRequested bool      `json:"deletionRequested,omitempty"`
	// Requests: CPU (cores) and memory (bytes) as the scheduler counts
	// them; Scheduled: they take room on the node (not Succeeded/Failed).
	CPURequest    float64 `json:"cpuRequest"`
	MemoryRequest float64 `json:"memoryRequest"`
	Scheduled     bool    `json:"scheduled"`
}

var podResource = schema.GroupResource{Resource: "pods"}

// pods serves the stored Pods (not deleted): ?namespace=, ?node=,
// ?owner= (the workload or the direct controller, Kind/name: a Deployment
// or its ReplicaSet), ?selector= (a label selector like app=web,tier=db).
func (s *Server) pods(w http.ResponseWriter, r *http.Request) {
	ns, node := r.URL.Query().Get("namespace"), r.URL.Query().Get("node")
	owner := r.URL.Query().Get("owner")
	selector, err := labels.Parse(r.URL.Query().Get("selector"))
	if err != nil {
		http.Error(w, "selector: "+err.Error(), http.StatusBadRequest)
		return
	}
	result := []Pod{}
	err = s.Store.LiveObjectsOf(r.Context(), podResource, func(row store.ObjectRow, data []byte) error {
		if ns != "" && row.Namespace != ns {
			return nil
		}
		if node != "" && !bytes.Contains(data, []byte(`"nodeName":"`+node+`"`)) {
			return nil // a quick test before decoding; checked below
		}
		var p corev1.Pod
		// Not decodable: listed with what the row knows.
		_ = json.Unmarshal(data, &p)
		pod := toPod(row, &p)
		if node != "" && pod.Node != node {
			return nil
		}
		// The workload: a Deployment, not its ReplicaSet.
		var meta unstructured.Unstructured
		meta.SetName(p.Name)
		meta.SetLabels(p.Labels)
		meta.SetOwnerReferences(p.OwnerReferences)
		if kind, name := usage.Owner(&meta, row.Name); kind != "Pod" {
			pod.Owner = kind + "/" + name
		}
		if owner != "" && pod.Owner != owner && !controlledBy(&p, owner) || !selector.Matches(labels.Set(p.Labels)) {
			return nil
		}
		result = append(result, pod)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	boots, err := s.Store.NodeBoots(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	markReboots(result, boots)
	s.writeJSON(w, result)
}

func toPod(row store.ObjectRow, p *corev1.Pod) Pod {
	out := Pod{
		UID: row.UID, Namespace: row.Namespace, Name: row.Name, Node: p.Spec.NodeName,
		Phase: string(p.Status.Phase), Containers: len(p.Spec.Containers),
		CreatedAt: p.CreationTimestamp.Time, DeletionRequested: p.DeletionTimestamp != nil,
		Scheduled: p.Spec.NodeName != "" && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed,
	}
	out.CPURequest, out.MemoryRequest = usage.PodRequests(&p.Spec)
	out.Status, out.Ready, out.Containers, out.Restarts = podStatus(p)
	for _, c := range p.Status.InitContainerStatuses {
		noteTermination(&out, c)
	}
	for _, c := range p.Status.ContainerStatuses {
		noteTermination(&out, c)
	}
	if out.LastTerminatedBy != "" {
		for _, c := range append(slices.Clone(p.Spec.InitContainers), p.Spec.Containers...) {
			if c.Name == out.LastTerminatedBy {
				if q, ok := c.Resources.Limits[corev1.ResourceMemory]; ok {
					out.LastTerminatedLimit = q.String()
				}
			}
		}
	}
	return out
}

// podStatus returns the STATUS, READY and RESTARTS columns of kubectl get
// pods (printPod of kubectl 1.3x): containers counts the app containers
// and the sidecars (restartable init containers).
func podStatus(p *corev1.Pod) (status string, ready, containers int, restarts int32) {
	containers = len(p.Spec.Containers)
	restartable := map[string]bool{}
	for _, c := range p.Spec.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			restartable[c.Name] = true
			containers++
		}
	}
	status = string(p.Status.Phase)
	if p.Status.Reason != "" {
		status = p.Status.Reason
	}
	initializing := false
	var sidecarRestarts int32
	for i, c := range p.Status.InitContainerStatuses {
		restarts += c.RestartCount
		if restartable[c.Name] {
			sidecarRestarts += c.RestartCount
		}
		switch {
		case c.State.Terminated != nil && c.State.Terminated.ExitCode == 0:
			continue
		case restartable[c.Name] && c.Started != nil && *c.Started:
			if c.Ready {
				ready++
			}
			continue
		case c.State.Terminated != nil:
			t := c.State.Terminated
			switch {
			case t.Reason != "":
				status = "Init:" + t.Reason
			case t.Signal != 0:
				status = "Init:Signal:" + itoa(t.Signal)
			default:
				status = "Init:ExitCode:" + itoa(t.ExitCode)
			}
		case c.State.Waiting != nil && c.State.Waiting.Reason != "" && c.State.Waiting.Reason != "PodInitializing":
			status = "Init:" + c.State.Waiting.Reason
		default:
			status = "Init:" + strconv.Itoa(i) + "/" + strconv.Itoa(len(p.Spec.InitContainers))
		}
		initializing = true
		break
	}
	if !initializing || podCondition(p, corev1.PodInitialized) {
		restarts = sidecarRestarts
		running := false
		// The first container wins, as in kubectl.
		for i := len(p.Status.ContainerStatuses) - 1; i >= 0; i-- {
			c := p.Status.ContainerStatuses[i]
			restarts += c.RestartCount
			switch {
			case c.State.Waiting != nil && c.State.Waiting.Reason != "":
				status = c.State.Waiting.Reason
			case c.State.Terminated != nil && c.State.Terminated.Reason != "":
				status = c.State.Terminated.Reason
			case c.State.Terminated != nil && c.State.Terminated.Signal != 0:
				status = "Signal:" + itoa(c.State.Terminated.Signal)
			case c.State.Terminated != nil:
				status = "ExitCode:" + itoa(c.State.Terminated.ExitCode)
			case c.Ready && c.State.Running != nil:
				running = true
				ready++
			}
		}
		if status == "Completed" && running {
			status = "NotReady"
			if podCondition(p, corev1.PodReady) {
				status = "Running"
			}
		}
	}
	switch {
	case p.DeletionTimestamp != nil && p.Status.Reason == "NodeLost":
		status = "Unknown"
	case p.DeletionTimestamp != nil && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed:
		status = "Terminating"
	}
	return status, ready, containers, restarts
}

func podCondition(p *corev1.Pod, t corev1.PodConditionType) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == t {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// rebootWindow: a container which terminated this long before its node
// booted again stopped because of the reboot.
const rebootWindow = 15 * time.Minute

// markReboots marks the terminations right before a reboot of the node.
// boots are by node uid, as store.NodeBoots returns them.
func markReboots(pods []Pod, bootsByUID map[string][]store.NodeBoot) {
	boots := map[string][]store.NodeBoot{}
	for _, list := range bootsByUID {
		for _, b := range list {
			boots[b.Node] = append(boots[b.Node], b)
		}
	}
	for i := range pods {
		p := &pods[i]
		if p.LastTerminatedAt.IsZero() || p.Node == "" {
			continue
		}
		for _, b := range boots[p.Node] {
			// konmon sees the new boot ID up to a minute (or more, while
			// it was down) after the reboot; the kubelet may stamp the
			// termination after it booted.
			if d := b.FirstSeen.Sub(p.LastTerminatedAt); b.Reboot && d >= -5*time.Minute && d <= rebootWindow {
				p.ByReboot = true
			}
		}
	}
}

// noteTermination keeps the newest termination of a container.
func noteTermination(p *Pod, c corev1.ContainerStatus) {
	t := c.LastTerminationState.Terminated
	if now := c.State.Terminated; now != nil && (t == nil || now.FinishedAt.After(t.FinishedAt.Time)) {
		t = now
	}
	if t == nil || t.Reason == "" || t.Reason == "Completed" {
		return
	}
	if at := t.FinishedAt.Time; at.After(p.LastTerminatedAt) || p.LastTermination == "" {
		p.LastTermination, p.LastTerminatedAt, p.LastTerminatedBy = t.Reason, at, c.Name
		if t.ExitCode != 0 {
			p.LastTermination += " (exit " + itoa(t.ExitCode) + ")"
		}
	}
}

func itoa(n int32) string {
	return strconv.Itoa(int(n))
}

// NodeSummary is what the database knows of a Node: its allocatable
// resources, the requests of the Pods scheduled on it, and its reboots.
type NodeSummary struct {
	AllocatableCPU    float64     `json:"allocatableCpu"`
	AllocatableMemory float64     `json:"allocatableMemory"`
	AllocatablePods   int64       `json:"allocatablePods"`
	RequestedCPU      float64     `json:"requestedCpu"`
	RequestedMemory   float64     `json:"requestedMemory"`
	Pods              int         `json:"pods"`
	Reboots           []time.Time `json:"reboots"`
}

// node serves the summary of a Node, by name.
func (s *Server) node(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := r.PathValue("name")
	row, data, err := s.Store.LiveObject(ctx, schema.GroupResource{Resource: "nodes"}, "", name)
	if err != nil {
		s.fail(w, err)
		return
	}
	if row == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	var n corev1.Node
	_ = json.Unmarshal(data, &n)
	sum := NodeSummary{Reboots: []time.Time{}}
	if q, ok := n.Status.Allocatable[corev1.ResourceCPU]; ok {
		sum.AllocatableCPU = q.AsApproximateFloat64()
	}
	if q, ok := n.Status.Allocatable[corev1.ResourceMemory]; ok {
		sum.AllocatableMemory = q.AsApproximateFloat64()
	}
	if q, ok := n.Status.Allocatable[corev1.ResourcePods]; ok {
		sum.AllocatablePods = q.Value()
	}
	err = s.Store.LiveObjectsOf(ctx, podResource, func(_ store.ObjectRow, data []byte) error {
		if !bytes.Contains(data, []byte(`"nodeName":"`+name+`"`)) {
			return nil
		}
		var p corev1.Pod
		if err := json.Unmarshal(data, &p); err != nil {
			return nil //nolint:nilerr // not decodable: not counted
		}
		if p.Spec.NodeName != name || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			return nil
		}
		cpu, mem := usage.PodRequests(&p.Spec)
		sum.RequestedCPU += cpu
		sum.RequestedMemory += mem
		sum.Pods++
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	boots, err := s.Store.NodeBoots(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, b := range boots[row.UID] {
		if b.Reboot {
			sum.Reboots = append(sum.Reboots, b.FirstSeen)
		}
	}
	s.writeJSON(w, sum)
}

// controlledBy reports whether the controller of a Pod is owner
// (Kind/name).
func controlledBy(p *corev1.Pod, owner string) bool {
	for _, ref := range p.OwnerReferences {
		if ref.Controller != nil && *ref.Controller && ref.Kind+"/"+ref.Name == owner {
			return true
		}
	}
	return false
}

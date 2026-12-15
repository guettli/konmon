package usage

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// WorkloadResources maps the kinds Owner returns to their resource.
var WorkloadResources = map[string]schema.GroupVersionResource{
	"Deployment":  {Group: "apps", Version: "v1", Resource: "deployments"},
	"StatefulSet": {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"DaemonSet":   {Group: "apps", Version: "v1", Resource: "daemonsets"},
	"ReplicaSet":  {Group: "apps", Version: "v1", Resource: "replicasets"},
	"CronJob":     {Group: "batch", Version: "v1", Resource: "cronjobs"},
	"Job":         {Group: "batch", Version: "v1", Resource: "jobs"},
	"Pod":         {Version: "v1", Resource: "pods"},
	"Rollout":     {Group: "argoproj.io", Version: "v1alpha1", Resource: "rollouts"},
}

// ContainerResources are the requests and limits of a container as
// written ("" if unset).
type ContainerResources struct {
	CPURequest    string `json:"cpuRequest,omitempty"`
	MemoryRequest string `json:"memoryRequest,omitempty"`
	CPULimit      string `json:"cpuLimit,omitempty"`
	MemoryLimit   string `json:"memoryLimit,omitempty"`
	// Init: an init container which runs before the others (not a
	// sidecar): its requests do not add to the Pod's.
	Init bool `json:"init,omitempty"`
	// Sidecar: an init container with restartPolicy Always, which runs
	// along the others.
	Sidecar bool `json:"sidecar,omitempty"`
}

// podSpecPaths are the paths of the pod spec in the workloads.
var podSpecPaths = [][]string{
	{"spec", "template", "spec"},                        // Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, Rollout
	{"spec", "jobTemplate", "spec", "template", "spec"}, // CronJob
	{"spec"}, // Pod
}

// ContainerResourcesOf returns the resources of a container (or init
// container) of a workload or Pod object.
func ContainerResourcesOf(obj map[string]any, container string) ContainerResources {
	for _, p := range podSpecPaths {
		spec, found, _ := unstructured.NestedMap(obj, p...)
		if !found {
			continue
		}
		for _, field := range []string{"containers", "initContainers"} {
			list, _, _ := unstructured.NestedSlice(spec, field)
			for _, c := range list {
				cm, _ := c.(map[string]any)
				if cm["name"] != container {
					continue
				}
				req, _, _ := unstructured.NestedMap(cm, "resources", "requests")
				lim, _, _ := unstructured.NestedMap(cm, "resources", "limits")
				sidecar := field == "initContainers" && cm["restartPolicy"] == "Always"
				return ContainerResources{
					CPURequest: quantityString(req["cpu"]), MemoryRequest: quantityString(req["memory"]),
					CPULimit: quantityString(lim["cpu"]), MemoryLimit: quantityString(lim["memory"]),
					Init: field == "initContainers" && !sidecar, Sidecar: sidecar,
				}
			}
		}
		return ContainerResources{}
	}
	return ContainerResources{}
}

func quantityString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// Replicas returns the number of Pods a workload object runs: spec.replicas
// (1 if unset), for a DaemonSet the desired number of scheduled Pods, 1 for
// Pods, Jobs and CronJobs (one run at a time).
func Replicas(kind string, obj map[string]any) int64 {
	switch kind {
	case "Deployment", "StatefulSet", "ReplicaSet", "Rollout":
		if n, ok := number(obj, "spec", "replicas"); ok {
			return n
		}
		return 1
	case "DaemonSet":
		n, _ := number(obj, "status", "desiredNumberScheduled")
		return n
	}
	return 1
}

// number reads an integer field of an object decoded from JSON (float64)
// or YAML (int64).
func number(obj map[string]any, fields ...string) (int64, bool) {
	v, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if !found || err != nil {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		return n, true
	case float64:
		return int64(n), true
	}
	return 0, false
}

// commandKinds are the kinds `kubectl set resources` can change, by their
// resource name: not Jobs (their pod template cannot be changed), not
// Pods, not custom resources like Rollouts.
var commandKinds = map[string]string{
	"Deployment":  "deployments",
	"StatefulSet": "statefulsets",
	"DaemonSet":   "daemonsets",
	"ReplicaSet":  "replicasets",
	"CronJob":     "cronjobs",
}

// SetResourcesCommand returns a kubectl command which sets the requests of
// a container; "" for a kind kubectl cannot change.
func SetResourcesCommand(namespace, kind, name, container, cpu, memory string) string {
	resource, ok := commandKinds[kind]
	if !ok {
		return ""
	}
	return fmt.Sprintf("kubectl -n %s set resources %s/%s -c %s --requests=cpu=%s,memory=%s",
		namespace, resource, name, container, cpu, memory)
}

// FormatCPU formats cores as a quantity of millicores (rounded).
func FormatCPU(cores float64) string {
	return resource.NewMilliQuantity(int64(cores*1000+0.5), resource.DecimalSI).String()
}

// FormatMemory formats bytes as Mi, rounded up.
func FormatMemory(bytes int64) string {
	return fmt.Sprintf("%dMi", (bytes+(1<<20)-1)>>20)
}

// Quantity parses a quantity as written in a manifest; false if it is
// empty or invalid.
func Quantity(s string) (resource.Quantity, bool) {
	if s == "" {
		return resource.Quantity{}, false
	}
	q, err := resource.ParseQuantity(s)
	return q, err == nil
}

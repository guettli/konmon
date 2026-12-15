package usage

import (
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestReplicas(t *testing.T) {
	for _, tc := range []struct {
		kind string
		obj  map[string]any
		want int64
	}{
		{"Deployment", decode(t, `{"spec":{"replicas":3}}`), 3},
		{"Deployment", map[string]any{"spec": map[string]any{"replicas": int64(2)}}, 2},
		{"StatefulSet", decode(t, `{"spec":{"replicas":0}}`), 0},
		{"Deployment", decode(t, `{"spec":{}}`), 1},
		{"Rollout", decode(t, `{"spec":{"replicas":4}}`), 4},
		{"DaemonSet", decode(t, `{"status":{"desiredNumberScheduled":5}}`), 5},
		{"CronJob", decode(t, `{"spec":{}}`), 1},
		{"Pod", decode(t, `{"spec":{}}`), 1},
	} {
		if got := Replicas(tc.kind, tc.obj); got != tc.want {
			t.Errorf("%s %v: got %d, want %d", tc.kind, tc.obj, got, tc.want)
		}
	}
}

func TestContainerResourcesOf(t *testing.T) {
	obj := decode(t, `{"spec":{"jobTemplate":{"spec":{"template":{"spec":{
		"initContainers":[{"name":"migrate","resources":{"requests":{"cpu":"1"}}},{"name":"proxy","restartPolicy":"Always","resources":{"limits":{"memory":"64Mi"}}}],
		"containers":[{"name":"app","resources":{"requests":{"cpu":"100m","memory":"1Gi"},"limits":{"cpu":"2"}}}]}}}}}}`)
	if got := ContainerResourcesOf(obj, "app"); got != (ContainerResources{CPURequest: "100m", MemoryRequest: "1Gi", CPULimit: "2"}) {
		t.Errorf("app: %+v", got)
	}
	if got := ContainerResourcesOf(obj, "migrate"); !got.Init || got.Sidecar || got.CPURequest != "1" {
		t.Errorf("init: %+v", got)
	}
	if got := ContainerResourcesOf(obj, "proxy"); got.Init || !got.Sidecar || got.MemoryLimit != "64Mi" {
		t.Errorf("sidecar: %+v", got)
	}
	if got := ContainerResourcesOf(obj, "nope"); got != (ContainerResources{}) {
		t.Errorf("missing: %+v", got)
	}
}

func TestSetResourcesCommand(t *testing.T) {
	if got := SetResourcesCommand("ns", "CronJob", "backup", "app", "5m", "4Mi"); got != "kubectl -n ns set resources cronjobs/backup -c app --requests=cpu=5m,memory=4Mi" {
		t.Errorf("got %q", got)
	}
	for _, kind := range []string{"Pod", "Job", "Rollout"} {
		if got := SetResourcesCommand("ns", kind, "x", "app", "5m", "4Mi"); got != "" {
			t.Errorf("%s: got %q", kind, got)
		}
	}
}

func TestPodRequests(t *testing.T) {
	var spec corev1.PodSpec
	err := json.Unmarshal([]byte(`{
		"initContainers":[{"name":"migrate","resources":{"requests":{"cpu":"2"}}},{"name":"proxy","restartPolicy":"Always","resources":{"requests":{"cpu":"100m","memory":"64Mi"}}}],
		"containers":[{"name":"app","resources":{"requests":{"cpu":"500m"},"limits":{"memory":"1Gi"}}}],
		"overhead":{"cpu":"10m"}}`), &spec)
	if err != nil {
		t.Fatal(err)
	}
	cpu, mem := PodRequests(&spec)
	// The init container (2) is more than app + sidecar (0.6); memory of
	// app is its limit, plus the sidecar.
	if cpu != 2.01 || mem != (1<<30)+(64<<20) {
		t.Errorf("got %v %v", cpu, mem)
	}
}

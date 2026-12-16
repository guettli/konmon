package web

import (
	"slices"
	"strings"
	"testing"
)

func TestWorkloadStatus(t *testing.T) {
	deploy := `{"metadata":{"generation":3},"spec":{"replicas":3},"status":{"observedGeneration":2,"readyReplicas":2,
		"updatedReplicas":1,"availableReplicas":2,"conditions":[{"type":"Available","status":"True"},
		{"type":"Progressing","status":"False","reason":"ProgressDeadlineExceeded","message":"too slow"}]}}`
	ws := workloadStatus("deployments.apps", []byte(deploy))
	if ws == nil || ws.Desired != 3 || ws.Ready != 2 || ws.Updated != 1 || !ws.Stale ||
		!slices.Equal(ws.Problems, []string{"Progressing=False ProgressDeadlineExceeded: too slow"}) {
		t.Errorf("deployment: %+v", ws)
	}
	ds := `{"status":{"desiredNumberScheduled":4,"numberReady":4,"updatedNumberScheduled":4,"numberAvailable":4}}`
	if ws := workloadStatus("daemonsets.apps", []byte(ds)); ws == nil || ws.Desired != 4 || ws.Available != 4 || ws.Stale || ws.Problems != nil {
		t.Errorf("daemonset: %+v", ws)
	}
	if workloadStatus("pods", []byte(`{}`)) != nil {
		t.Error("a Pod is no workload")
	}
}

func TestPodContainers(t *testing.T) {
	pod := `{"spec":{
		"initContainers":[{"name":"setup","image":"busybox"},{"name":"proxy","image":"envoy","restartPolicy":"Always"}],
		"containers":[{"name":"app","image":"app:1","resources":{"requests":{"cpu":"100m","memory":"64Mi"},"limits":{"memory":"128Mi"}}}]},
		"status":{
		"initContainerStatuses":[{"name":"setup","state":{"terminated":{"reason":"Completed","exitCode":0}}},
			{"name":"proxy","ready":true,"state":{"running":{"startedAt":"2026-01-01T00:00:00Z"}}}],
		"containerStatuses":[{"name":"app","restartCount":3,"state":{"waiting":{"reason":"CrashLoopBackOff"}},
			"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"finishedAt":"2026-01-01T01:00:00Z"}}}]}}`
	cs := podContainers([]byte(pod))
	got := make([]string, 0, len(cs))
	for _, c := range cs {
		got = append(got, strings.Join([]string{c.Name, c.Type, c.State, c.Last, c.CPURequest, c.MemoryLimit}, "|"))
	}
	want := []string{
		"setup|init|terminated: Completed (exit 0)|||",
		"proxy|sidecar|running|||",
		"app|container|waiting: CrashLoopBackOff|OOMKilled (exit 137)|100m|128Mi",
	}
	if !slices.Equal(got, want) || cs[2].Restarts != 3 {
		t.Errorf("got %q", got)
	}
}

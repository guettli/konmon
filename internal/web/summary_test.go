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
	paused := `{"spec":{"replicas":1},"status":{"readyReplicas":1,"updatedReplicas":1,"availableReplicas":1,
		"conditions":[{"type":"Progressing","status":"Unknown","reason":"DeploymentPaused"}]}}`
	if ws := workloadStatus("deployments.apps", []byte(paused)); ws == nil || ws.Problems != nil {
		t.Errorf("paused: %+v", ws)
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
	// Completed init: fine; CrashLoopBackOff: a problem.
	if cs[0].Problem || cs[1].Problem || !cs[2].Problem {
		t.Errorf("problems: %+v", cs)
	}
	// A failed init container and a finished Job container.
	failed := podContainers([]byte(`{"spec":{"initContainers":[{"name":"i"}],"containers":[{"name":"c"}]},"status":{
		"initContainerStatuses":[{"name":"i","state":{"terminated":{"reason":"Error","exitCode":1}}}],
		"containerStatuses":[{"name":"c","state":{"waiting":{"reason":"PodInitializing"}}}]}}`))
	job := podContainers([]byte(`{"spec":{"containers":[{"name":"c"}]},"status":{
		"containerStatuses":[{"name":"c","state":{"terminated":{"reason":"Completed","exitCode":0}}}]}}`))
	if !failed[0].Problem || failed[1].Problem || job[0].Problem {
		t.Errorf("failed init %+v, job %+v", failed, job)
	}
}

func TestJobStatus(t *testing.T) {
	job := `{"spec":{"completions":3},"status":{"active":1,"succeeded":1,"failed":2,
		"conditions":[{"type":"Failed","status":"True","reason":"BackoffLimitExceeded"}]}}`
	js := jobStatus("jobs.batch", []byte(job))
	if js == nil || js.Active != 1 || js.Succeeded != 1 || js.Failed != 2 || js.Completions != 3 || js.Done != "Failed (BackoffLimitExceeded)" {
		t.Errorf("job: %+v", js)
	}
	cron := `{"spec":{"schedule":"*/5 * * * *","suspend":true},"status":{"active":[{"name":"a"},{"name":"b"}],
		"lastScheduleTime":"2026-01-01T00:05:00Z","lastSuccessfulTime":"2026-01-01T00:01:00Z"}}`
	cs := jobStatus("cronjobs.batch", []byte(cron))
	if cs == nil || cs.Active != 2 || !cs.Suspended || cs.Schedule != "*/5 * * * *" || cs.LastSchedule.IsZero() || cs.LastSuccessful.IsZero() {
		t.Errorf("cronjob: %+v", cs)
	}
	// 1.30+: SuccessCriteriaMet before Complete.
	early := `{"status":{"succeeded":1,"conditions":[{"type":"SuccessCriteriaMet","status":"True","reason":"CompletionsReached"}]}}`
	if js := jobStatus("jobs.batch", []byte(early)); js == nil || js.Done != "Complete (CompletionsReached)" {
		t.Errorf("early: %+v", js)
	}
	if jobStatus("deployments.apps", []byte(`{}`)) != nil {
		t.Error("a Deployment is no Job")
	}
}

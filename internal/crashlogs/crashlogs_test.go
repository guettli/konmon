package crashlogs

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/guettli/konmon/internal/store"
)

var t0 = time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)

func terminated(id string, code int32, reason string) *corev1.ContainerStateTerminated {
	return &corev1.ContainerStateTerminated{ContainerID: id, ExitCode: code, Reason: reason, FinishedAt: metav1.NewTime(t0)}
}

func crashingPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web", UID: "uid-web"},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{
				// Succeeded: no crash.
				{Name: "setup", State: corev1.ContainerState{Terminated: terminated("c://setup", 0, "Completed")}},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "app", RestartCount: 3,
					State:                corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
					LastTerminationState: corev1.ContainerState{Terminated: terminated("c://app-3", 137, "OOMKilled")},
				},
				// A lost container: no ID, no logs.
				{Name: "lost", State: corev1.ContainerState{Terminated: terminated("", 137, "ContainerStatusUnknown")}},
				// Ended and not restarted (yet): the current instance.
				{Name: "job", State: corev1.ContainerState{Terminated: terminated("c://job-0", 1, "Error")}},
			},
		},
	}
}

func toUnstructured(t *testing.T, pod *corev1.Pod) *unstructured.Unstructured {
	t.Helper()
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	if err != nil {
		t.Fatal(err)
	}
	return &unstructured.Unstructured{Object: m}
}

func TestFailed(t *testing.T) {
	jobs := failed(crashingPod())
	if len(jobs) != 2 || jobs[0].log.ContainerID != "c://app-3" || jobs[1].log.ContainerID != "c://job-0" {
		t.Fatalf("failed: %+v", jobs)
	}
	if l := jobs[0].log; l.Reason != "OOMKilled" || l.ExitCode != 137 || l.RestartCount != 3 || !l.FinishedAt.Equal(t0) || l.Pod != "web" {
		t.Errorf("app: %+v", l)
	}
}

func TestEnqueue(t *testing.T) {
	now := t0
	c := &Collector{Now: func() time.Time { return now }}
	c.init()
	pod := crashingPod()
	c.Observe(toUnstructured(t, pod))
	c.Observe(toUnstructured(t, pod))
	if len(c.queue) != 2 {
		t.Fatalf("queued %d, want 2 (once per instance)", len(c.queue))
	}
	// The next crash of app within 10 minutes: skipped (crash loop).
	pod.Status.ContainerStatuses[0].LastTerminationState.Terminated = terminated("c://app-4", 1, "Error")
	now = t0.Add(5 * time.Minute)
	c.Observe(toUnstructured(t, pod))
	if len(c.queue) != 2 {
		t.Fatalf("crash loop: queued %d", len(c.queue))
	}
	now = t0.Add(11 * time.Minute)
	c.Observe(toUnstructured(t, pod))
	if len(c.queue) != 3 {
		t.Fatalf("after 10m: queued %d", len(c.queue))
	}
	// A full queue drops.
	for i := len(c.queue); i < queueSize; i++ {
		c.queue <- job{}
	}
	pod.UID = "uid-other"
	pod.Status.ContainerStatuses[0].LastTerminationState.Terminated.ContainerID = "c://other-app"
	pod.Status.ContainerStatuses[2].State.Terminated.ContainerID = "c://other-job"
	c.Observe(toUnstructured(t, pod))
	if c.dropped != 2 {
		t.Errorf("dropped %d", c.dropped)
	}
}

func TestRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// Stored before: not read again.
	err = st.Update(ctx, func(tx *store.Tx) error {
		return tx.AddCrashLog(&store.CrashLog{UID: "uid-old", Pod: "old", Container: "app", ContainerID: "c://old", FetchedAt: t0, FinishedAt: t0})
	})
	if err != nil {
		t.Fatal(err)
	}
	pod := crashingPod()
	// job restarted since it was seen: its instance is the previous one now.
	pod.Status.ContainerStatuses[2].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	pod.Status.ContainerStatuses[2].LastTerminationState.Terminated = terminated("c://job-0", 1, "Error")
	client := fake.NewClientset(pod)
	var mu sync.Mutex
	asked := map[string]corev1.PodLogOptions{}
	client.PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "log" {
			return false, nil, nil
		}
		opts, _ := action.(k8stesting.GenericActionImpl).Value.(*corev1.PodLogOptions)
		mu.Lock()
		asked[opts.Container] = *opts
		mu.Unlock()
		return true, &runtime.Unknown{Raw: []byte("panic: boom\n")}, nil
	})
	c := &Collector{Client: client.CoreV1(), Store: st, Rate: 1000, Now: func() time.Time { return t0 }}
	c.init()
	for _, j := range failed(crashingPod()) {
		c.enqueue(j)
	}
	gone := job{log: store.CrashLog{UID: "uid-gone", Namespace: "shop", Pod: "gone", Container: "app", ContainerID: "c://gone"}}
	again := job{log: store.CrashLog{UID: "uid-old", Namespace: "shop", Pod: "old", Container: "app", ContainerID: "c://old"}}
	c.queue <- gone
	c.queue <- again
	done := make(chan error)
	go func() { done <- c.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		logs, err := st.CrashLogs(ctx, "uid-gone")
		if err != nil {
			t.Fatal(err)
		}
		if len(logs) == 1 || time.Now().After(deadline) {
			if len(logs) != 1 || logs[0].Error == "" || logs[0].Logs != "" {
				t.Fatalf("gone: %+v", logs)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	logs, err := st.CrashLogs(context.Background(), "uid-web")
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 {
		t.Fatalf("web: %+v", logs)
	}
	for _, l := range logs {
		if l.Logs != "panic: boom\n" || l.Error != "" {
			t.Errorf("%s: %+v", l.Container, l)
		}
	}
	if !asked["app"].Previous || !asked["job"].Previous || !asked["app"].Timestamps || *asked["app"].TailLines != DefaultLines {
		t.Errorf("asked: %+v", asked)
	}
	if old, _ := st.CrashLogs(context.Background(), "uid-old"); len(old) != 1 || old[0].Namespace != "" {
		t.Errorf("old read again: %+v", old)
	}
}

func TestWhere(t *testing.T) {
	pod := crashingPod()
	for id, want := range map[string][2]bool{
		"c://app-3": {true, true},
		"c://job-0": {false, true},
		"c://app-2": {false, false},
	} {
		container := "app"
		if id == "c://job-0" {
			container = "job"
		}
		previous, ok := where(pod, container, id)
		if previous != want[0] || ok != want[1] {
			t.Errorf("%s: %v %v", id, previous, ok)
		}
	}
}

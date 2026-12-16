package crashlogs

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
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
	c := &Collector{Now: func() time.Time { return now }, MaxAge: time.Hour}
	c.init()
	pod := crashingPod()
	c.Observe(toUnstructured(t, pod))
	c.Observe(toUnstructured(t, pod))
	if len(c.queue) != 2 {
		t.Fatalf("queued %d, want 2 (once per instance)", len(c.queue))
	}
	// Crash loop: the next crashes of app within 10 minutes wait, the
	// newest replaces older ones.
	for i, id := range []string{"c://app-4", "c://app-5"} {
		now = t0.Add(time.Duration(i+1) * time.Minute)
		pod.Status.ContainerStatuses[0].LastTerminationState.Terminated = terminated(id, 1, "Error")
		pod.Status.ContainerStatuses[0].LastTerminationState.Terminated.FinishedAt = metav1.NewTime(now)
		c.Observe(toUnstructured(t, pod))
	}
	if len(c.queue) != 2 || len(c.pending) != 1 || c.pending["uid-web/app"].log.ContainerID != "c://app-5" {
		t.Fatalf("crash loop: queued %d, pending %+v", len(c.queue), c.pending)
	}
	// Not read although the container runs stably now: after 10 minutes.
	now = t0.Add(9 * time.Minute)
	c.sweep(now)
	if len(c.queue) != 2 {
		t.Fatalf("too early: queued %d", len(c.queue))
	}
	now = t0.Add(11 * time.Minute)
	c.sweep(now)
	if len(c.queue) != 3 || len(c.pending) != 0 {
		t.Fatalf("after 10m: queued %d, pending %d", len(c.queue), len(c.pending))
	}
	// A full queue: waits, is not lost.
	for i := len(c.queue); i < queueSize; i++ {
		c.queue <- job{}
	}
	other := crashingPod()
	other.UID = "uid-other"
	other.Status.ContainerStatuses[0].LastTerminationState.Terminated.ContainerID = "c://other-app"
	other.Status.ContainerStatuses[0].LastTerminationState.Terminated.FinishedAt = metav1.NewTime(now)
	other.Status.ContainerStatuses[2].State.Terminated = nil
	c.Observe(toUnstructured(t, other))
	if c.dropped != 1 || len(c.pending) != 1 {
		t.Fatalf("full: dropped %d, pending %d", c.dropped, len(c.pending))
	}
	<-c.queue
	c.sweep(now)
	if len(c.pending) != 0 || len(c.queue) != queueSize {
		t.Errorf("after room: pending %d, queued %d", len(c.pending), len(c.queue))
	}
	// Older than MaxAge: not read.
	old := crashingPod()
	old.UID = "uid-old"
	old.Status.ContainerStatuses[0].LastTerminationState.Terminated.ContainerID = "c://old"
	old.Status.ContainerStatuses[2].State.Terminated = nil
	now = t0.Add(2 * time.Hour)
	c.Observe(toUnstructured(t, old))
	if _, ok := c.seen["c://old"]; ok {
		t.Error("old instance considered")
	}
	// Old entries are forgotten.
	c.sweep(t0.Add(25 * time.Hour))
	if len(c.seen) != 0 || len(c.last) != 0 {
		t.Errorf("not forgotten: %d %d", len(c.seen), len(c.last))
	}
}

// logReactor answers log reads of the fake client: fail the first reads
// of a container, then body.
type logReactor struct {
	mu    sync.Mutex
	asked []corev1.PodLogOptions
	fail  map[string]int
	// onRead is called after a read (to change the Pod meanwhile).
	onRead func(container string)
}

func (r *logReactor) react(action k8stesting.Action) (bool, runtime.Object, error) {
	if action.GetSubresource() != "log" {
		return false, nil, nil
	}
	opts, _ := action.(k8stesting.GenericActionImpl).Value.(*corev1.PodLogOptions)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, *opts)
	if r.fail[opts.Container] > 0 {
		r.fail[opts.Container]--
		if opts.Container == "secret" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods/log"}, "web", errors.New("no"))
		}
		return true, nil, apierrors.NewInternalError(errors.New("kubelet down"))
	}
	if r.onRead != nil {
		r.onRead(opts.Container)
	}
	return true, &runtime.Unknown{Raw: []byte("panic: boom\n")}, nil
}

func TestRun(t *testing.T) {
	old := sweepEvery
	sweepEvery = 5 * time.Millisecond
	t.Cleanup(func() { sweepEvery = old })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// Stored before (an earlier konmon): not read again.
	err = st.Update(ctx, func(tx *store.Tx) error {
		return tx.AddCrashLog(&store.CrashLog{UID: "uid-web", Pod: "web", Container: "app", ContainerID: "c://stored", FetchedAt: t0, FinishedAt: t0})
	})
	if err != nil {
		t.Fatal(err)
	}
	pod := crashingPod()
	// job restarted since it was seen: its instance is the previous one now.
	pod.Status.ContainerStatuses[2].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	pod.Status.ContainerStatuses[2].LastTerminationState.Terminated = terminated("c://job-0", 1, "Error")
	pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses,
		corev1.ContainerStatus{Name: "flaky", LastTerminationState: corev1.ContainerState{Terminated: terminated("c://flaky-1", 1, "Error")}},
		corev1.ContainerStatus{Name: "secret", LastTerminationState: corev1.ContainerState{Terminated: terminated("c://secret-1", 1, "Error")}},
		corev1.ContainerStatus{Name: "moving", State: corev1.ContainerState{Terminated: terminated("c://moving-1", 1, "Error")}},
	)
	client := fake.NewClientset(pod)
	r := &logReactor{fail: map[string]int{"flaky": 1, "secret": 1}}
	// moving restarts while its logs are read: its instance is the
	// previous one then.
	moved := false
	r.onRead = func(container string) {
		if container != "moving" || moved {
			return
		}
		moved = true
		p := pod.DeepCopy()
		p.Status.ContainerStatuses[5].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
		p.Status.ContainerStatuses[5].LastTerminationState.Terminated = terminated("c://moving-1", 1, "Error")
		if err := client.Tracker().Update(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, p, "shop"); err != nil {
			t.Error(err)
		}
	}
	client.PrependReactor("get", "pods", r.react)
	var mu sync.Mutex
	now := t0
	c := &Collector{Client: client.CoreV1(), Store: st, Rate: 1000, Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}}
	c.init()
	for _, j := range failed(crashingPod()) {
		c.enqueue(j, t0)
	}
	for _, name := range []string{"flaky", "secret", "moving"} {
		c.enqueue(job{log: store.CrashLog{UID: "uid-web", Namespace: "shop", Pod: "web", Container: name, ContainerID: "c://" + name + "-1"}}, t0)
	}
	c.enqueue(job{log: store.CrashLog{UID: "uid-gone", Namespace: "shop", Pod: "gone", Container: "app", ContainerID: "c://gone"}}, t0)
	c.enqueue(job{log: store.CrashLog{UID: "uid-web", Namespace: "shop", Pod: "web", Container: "app", ContainerID: "c://stored"}}, t0)
	done := make(chan error)
	go func() { done <- c.Run(ctx) }()
	want := map[string]string{"app": "logs", "job": "logs", "flaky": "logs", "secret": "error", "moving": "logs"}
	deadline := time.Now().Add(10 * time.Second)
	var logs []store.CrashLog
	for time.Now().Before(deadline) {
		// Retries come after a minute.
		mu.Lock()
		now = now.Add(time.Minute)
		mu.Unlock()
		if logs, err = st.CrashLogs(ctx, "uid-web"); err != nil {
			t.Fatal(err)
		}
		gone, _ := st.CrashLogs(ctx, "uid-gone")
		if len(logs) == len(want)+1 && len(gone) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, l := range logs {
		switch {
		case l.ContainerID == "c://stored":
		case l.Error != "":
			got[l.Container] = "error"
		case l.Logs == "panic: boom\n":
			got[l.Container] = "logs"
		default:
			got[l.Container] = "?" + l.Logs
		}
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q (%+v)", k, got[k], v, logs)
		}
	}
	gone, _ := st.CrashLogs(context.Background(), "uid-gone")
	if len(gone) != 1 || gone[0].Error == "" {
		t.Errorf("gone: %+v", gone)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	reads := map[string][]bool{}
	for _, o := range r.asked {
		reads[o.Container] = append(reads[o.Container], o.Previous)
		if !o.Timestamps || *o.TailLines != DefaultLines {
			t.Errorf("options: %+v", o)
		}
	}
	// app and job: the previous instance, once; flaky: again after a
	// failure; secret: forbidden is final; moving: read again as the
	// previous instance.
	for k, w := range map[string][]bool{"app": {true}, "job": {true}, "flaky": {true, true}, "secret": {true}, "moving": {false, true}} {
		if len(reads[k]) != len(w) {
			t.Errorf("%s reads: %v, want %v", k, reads[k], w)
			continue
		}
		for i := range w {
			if reads[k][i] != w[i] {
				t.Errorf("%s reads: %v, want %v", k, reads[k], w)
			}
		}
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

func TestStillThere(t *testing.T) {
	status := func(state, last corev1.ContainerState) *corev1.Pod {
		return &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", State: state, LastTerminationState: last},
		}}}
	}
	ended := corev1.ContainerState{Terminated: terminated("c://1", 1, "Error")}
	waiting := corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	newer := corev1.ContainerState{Terminated: terminated("c://2", 1, "Error")}
	for name, c := range map[string]struct {
		pod      *corev1.Pod
		previous bool
		want     bool
	}{
		"current still ended":              {status(ended, corev1.ContainerState{}), false, true},
		"crash loop: moved, waits":         {status(waiting, ended), false, true},
		"restarted: a newer one runs":      {status(running, ended), false, false},
		"previous still previous":          {status(running, ended), true, true},
		"previous replaced by a newer one": {status(running, newer), true, false},
		"current replaced":                 {status(newer, ended), false, false},
	} {
		if got := stillThere(c.pod, "app", "c://1", c.previous); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestRetryIsNotACrashLoop(t *testing.T) {
	now := t0
	c := &Collector{Now: func() time.Time { return now }}
	c.init()
	j := job{log: store.CrashLog{UID: "u", Container: "app", ContainerID: "c://1", FinishedAt: t0}}
	c.enqueue(j, now)
	<-c.queue
	// A newer instance of the container waits (crash loop).
	c.enqueue(job{log: store.CrashLog{UID: "u", Container: "app", ContainerID: "c://2", FinishedAt: t0.Add(time.Second)}}, now)
	if !c.retry(j) || len(c.pending) != 2 {
		t.Fatalf("retry not kept: %+v", c.pending)
	}
	now = t0.Add(retryAfter)
	c.sweep(now)
	if len(c.queue) != 1 || (<-c.queue).log.ContainerID != "c://1" {
		t.Fatal("retry not queued after retryAfter")
	}
	j.tries = attempts - 1
	if c.retry(j) {
		t.Error("retried beyond attempts")
	}
}

func TestReadKeepsLogsOfAPodDeletedMeanwhile(t *testing.T) {
	pod := crashingPod()
	client := fake.NewClientset(pod)
	r := &logReactor{onRead: func(string) {
		if err := client.Tracker().Delete(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, "shop", "web"); err != nil {
			t.Error(err)
		}
	}}
	client.PrependReactor("get", "pods", r.react)
	c := &Collector{Client: client.CoreV1()}
	j := failed(pod)[0]
	if err := c.read(t.Context(), &j); err != nil || j.log.Logs != "panic: boom\n" || j.log.Error != "" {
		t.Errorf("read: %v %+v", err, j.log)
	}
}

func TestOwners(t *testing.T) {
	yes := true
	pod := crashingPod()
	pod.Labels = map[string]string{"pod-template-hash": "5d8f"}
	pod.OwnerReferences = []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-5d8f", Controller: &yes}}
	jobs := failed(pod)
	if l := jobs[0].log; l.Owner != "Deployment/web" || l.Controller != "ReplicaSet/web-5d8f" {
		t.Errorf("owner %q controller %q", l.Owner, l.Controller)
	}
	// A bare Pod and a static Pod: none.
	pod.OwnerReferences = []metav1.OwnerReference{{Kind: "Node", Name: "n1", Controller: &yes}}
	if o, c := owners(pod); o != "" || c != "" {
		t.Errorf("static: %q %q", o, c)
	}
	pod.OwnerReferences = nil
	if o, c := owners(pod); o != "" || c != "" {
		t.Errorf("bare: %q %q", o, c)
	}
}

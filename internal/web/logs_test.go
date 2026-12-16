package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/guettli/konmon/internal/store"
)

func TestPodLogs(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	podGVR := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, name := range []string{"web", "other", "gone", "missing"} {
			ref := store.ObjectRef{GVR: podGVR, Kind: "Pod", Namespace: "shop", Name: name, UID: "uid-" + name}
			if _, err := tx.UpsertObject(ref, "1", name, []byte(`{"spec":{"containers":[{"name":"app"}]}}`), false, t0); err != nil {
				return err
			}
		}
		deploy := store.ObjectRef{GVR: deployGVR, Kind: "Deployment", Namespace: "shop", Name: "web", UID: "uid-deploy"}
		if _, err := tx.UpsertObject(deploy, "1", "d", []byte(`{}`), false, t0); err != nil {
			return err
		}
		return tx.MarkDeleted("uid-gone", t0)
	})
	if err != nil {
		t.Fatal(err)
	}
	always := corev1.ContainerRestartPolicyAlways
	web := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web", UID: types.UID("uid-web")},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "setup"}, {Name: "proxy", RestartPolicy: &always}},
			Containers:     []corev1.Container{{Name: "app"}, {Name: "pending"}},
		},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{
				{Name: "setup", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: "c://1"}}},
				{Name: "proxy", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "app", RestartCount: 2,
					State:                corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
					LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, ContainerID: "c://2"}},
				},
				{Name: "pending", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}},
			},
		},
	}
	// Recreated with the same name: another UID.
	other := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "other", UID: "uid-new"}}
	client := fake.NewClientset(web, other)
	var mu sync.Mutex
	var asked []corev1.PodLogOptions
	client.PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "log" {
			return false, nil, nil
		}
		opts, _ := action.(k8stesting.GenericActionImpl).Value.(*corev1.PodLogOptions)
		mu.Lock()
		asked = append(asked, *opts)
		mu.Unlock()
		return true, &runtime.Unknown{Raw: []byte("line 1\nline 2\n")}, nil
	})

	off := (&Server{Store: st}).Handler()
	if rec := get(t, off, "/api/objects/uid-web/logs", nil); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "--logs") {
		t.Errorf("off: %d %s", rec.Code, rec.Body)
	}
	var d objectDetail
	get(t, off, "/api/objects/uid-web", &d)
	if d.Logs {
		t.Error("off: object says logs")
	}

	h := (&Server{Store: st, Pods: client.CoreV1()}).Handler()
	get(t, h, "/api/objects/uid-web", &d)
	if !d.Logs {
		t.Error("on: object says no logs")
	}
	// Default: the container which failed (app), not the init ones.
	var l Logs
	get(t, h, "/api/objects/uid-web/logs?lines=50", &l)
	if l.Container != "app" || l.Logs != "line 1\nline 2\n" || l.Lines != 50 {
		t.Errorf("default: %+v", l)
	}
	if len(asked) != 1 || asked[0].Container != "app" || *asked[0].TailLines != 50 || asked[0].Previous {
		t.Errorf("asked: %+v", asked)
	}
	names := make([]string, 0, len(l.Containers))
	for _, c := range l.Containers {
		names = append(names, c.Name+"/"+c.Type)
	}
	if got := strings.Join(names, " "); got != "setup/init proxy/sidecar app/container pending/container" {
		t.Errorf("containers: %s", got)
	}
	if c := l.Containers[2]; !c.Started || !c.Previous || c.Restarts != 2 {
		t.Errorf("app: %+v", c)
	}

	var prev Logs
	get(t, h, "/api/objects/uid-web/logs?container=app&previous=1&timestamps=1", &prev)
	if !prev.Previous || !prev.Timestamps || prev.Lines != defaultLogLines || len(asked) != 2 || !asked[1].Previous || !asked[1].Timestamps || asked[0].Timestamps {
		t.Errorf("previous: %+v %+v", prev, asked)
	}

	// No previous instance, never started: a message, no request.
	var noPrev, pending Logs
	get(t, h, "/api/objects/uid-web/logs?container=setup&previous=1", &noPrev)
	get(t, h, "/api/objects/uid-web/logs?container=pending", &pending)
	if noPrev.Message == "" || pending.Message == "" || noPrev.Logs != "" || len(asked) != 2 {
		t.Errorf("messages: %+v %+v %d", noPrev, pending, len(asked))
	}

	for path, code := range map[string]int{
		"/api/objects/uid-web/logs?container=nope": http.StatusNotFound,
		"/api/objects/uid-web/logs?lines=0":        http.StatusBadRequest,
		"/api/objects/uid-web/logs?lines=5001":     http.StatusBadRequest,
		"/api/objects/uid-other/logs":              http.StatusConflict,
		"/api/objects/uid-gone/logs":               http.StatusNotFound,
		"/api/objects/uid-missing/logs":            http.StatusNotFound,
		"/api/objects/uid-deploy/logs":             http.StatusNotFound,
		"/api/objects/uid-unknown/logs":            http.StatusNotFound,
	} {
		if rec := get(t, h, path, nil); rec.Code != code {
			t.Errorf("%s: %d %s, want %d", path, rec.Code, rec.Body, code)
		}
	}
	if len(asked) != 2 {
		t.Errorf("logs read for failed requests: %+v", asked)
	}
}

func TestIsLogsPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/objects/u1/logs":      true,
		"/api/objects/u1":           false,
		"/api/objects/u1/usedby":    false,
		"/api/objects/u1/x/logs":    false,
		"/api/objectsx/u1/logs":     false,
		"/api/nodes/logs/drain":     false,
		"/api/objects//logs":        true,
		"/api/objects/u1/logs/more": false,
	} {
		if got := isLogsPath(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

func TestLogContainers(t *testing.T) {
	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			InitContainers:      []corev1.Container{{Name: "setup"}},
			Containers:          []corev1.Container{{Name: "app"}, {Name: "lost"}},
			EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug"}}},
		},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{
				{Name: "setup", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: "c://1"}}},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				// A lost Pod: terminated without a container, no logs.
				{Name: "lost", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "ContainerStatusUnknown"}}},
			},
			EphemeralContainerStatuses: []corev1.ContainerStatus{
				{Name: "debug", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
		},
	}
	cs := logContainers(pod)
	got := make([]string, 0, len(cs))
	for _, c := range cs {
		got = append(got, c.Name+"/"+c.Type+"/"+strconv.FormatBool(c.Started))
	}
	if s := strings.Join(got, " "); s != "setup/init/true app/container/true lost/container/false debug/ephemeral/true" {
		t.Errorf("containers: %s", s)
	}
	// "lost" failed: PickContainer chooses it (like the alert annotation).
	if c := defaultContainer(pod, cs); c != "lost" {
		t.Errorf("default: %s", c)
	}
	// None failed: the first main container, not the init one.
	pod.Status.ContainerStatuses[1].State.Terminated.ExitCode = 0
	if c := defaultContainer(pod, cs); c != "app" {
		t.Errorf("default without a failure: %s", c)
	}
}

func TestLogFail(t *testing.T) {
	gr := schema.GroupResource{Resource: "pods"}
	for name, c := range map[string]struct {
		err  error
		code int
	}{
		"forbidden":   {apierrors.NewForbidden(gr, "web", errors.New("no pods/log")), http.StatusForbidden},
		"bad request": {apierrors.NewBadRequest("previous terminated container not found"), http.StatusBadGateway},
		"401":         {apierrors.NewUnauthorized("kubelet"), http.StatusBadGateway},
		"500":         {apierrors.NewInternalError(errors.New("boom")), http.StatusBadGateway},
		"timeout":     {context.DeadlineExceeded, http.StatusGatewayTimeout},
		"other":       {errors.New("connection refused"), http.StatusInternalServerError},
	} {
		rec := httptest.NewRecorder()
		(&Server{}).logFail(rec, c.err)
		if rec.Code != c.code {
			t.Errorf("%s: %d, want %d", name, rec.Code, c.code)
		}
	}
}

func TestPodLogsTruncated(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	ref := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "pods"}, Kind: "Pod", Namespace: "shop", Name: "web", UID: "uid-web"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		_, err := tx.UpsertObject(ref, "1", "h", []byte(`{}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	client := fake.NewClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web", UID: "uid-web"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
		}},
	})
	big := strings.Repeat("x", 100) + "\n"
	client.PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "log" {
			return false, nil, nil
		}
		return true, &runtime.Unknown{Raw: []byte(strings.Repeat(big, 3*maxLogBytes/len(big)) + "last\n")}, nil
	})
	var l Logs
	get(t, (&Server{Store: st, Pods: client.CoreV1()}).Handler(), "/api/objects/uid-web/logs", &l)
	if !l.Truncated || len(l.Logs) > maxLogBytes+100 || !strings.HasPrefix(l.Logs, "[... truncated by konmon ...]\nxxx") ||
		!strings.HasSuffix(l.Logs, "x\nlast\n") {
		t.Errorf("truncated %t, %d bytes, %q...%q", l.Truncated, len(l.Logs), l.Logs[:40], l.Logs[len(l.Logs)-10:])
	}
}

func TestCrashLogsAPI(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		return tx.AddCrashLog(&store.CrashLog{
			UID: "uid-web", Namespace: "shop", Pod: "web", Container: "app", ContainerID: "c1", RestartCount: 4,
			FinishedAt: t0, Reason: "OOMKilled", ExitCode: 137, FetchedAt: t0, Logs: "out of memory\n",
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(t, (&Server{Store: st}).Handler(), "/api/objects/uid-web/crashlogs", nil); rec.Code != http.StatusNotFound {
		t.Errorf("off: %d", rec.Code)
	}
	h := (&Server{Store: st, CrashLogs: true}).Handler()
	var logs []CrashLog
	get(t, h, "/api/objects/uid-web/crashlogs", &logs)
	if len(logs) != 1 || logs[0].Logs != "out of memory\n" || logs[0].Reason != "OOMKilled" || logs[0].RestartCount != 4 {
		t.Errorf("logs: %+v", logs)
	}
	var none []CrashLog
	get(t, h, "/api/objects/uid-other/crashlogs", &none)
	if none == nil || len(none) != 0 {
		t.Errorf("none: %#v", none)
	}
}

func TestAllCrashLogsAPI(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for i, ns := range []string{"shop", "db", "shop"} {
			err := tx.AddCrashLog(&store.CrashLog{
				UID: fmt.Sprintf("uid-%d", i), Namespace: ns, Pod: "web", Container: "app", ContainerID: "c1",
				RestartCount: 4, FinishedAt: t0, Reason: "OOMKilled", ExitCode: 137,
				FetchedAt: t0.Add(time.Duration(i) * time.Minute), Logs: "SECRET=hunter2\n",
				Owner: map[int]string{0: "Deployment/web"}[i],
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(t, (&Server{Store: st}).Handler(), "/api/crashlogs", nil); rec.Code != http.StatusNotFound {
		t.Errorf("off: %d", rec.Code)
	}
	var sum summary
	get(t, (&Server{Store: st}).Handler(), "/api/summary", &sum)
	if sum.CrashLogs {
		t.Error("summary: crash logs on")
	}
	h := (&Server{Store: st, CrashLogs: true}).Handler()
	get(t, h, "/api/summary", &sum)
	if !sum.CrashLogs {
		t.Error("summary: crash logs off")
	}
	rec := get(t, h, "/api/crashlogs", nil)
	if strings.Contains(rec.Body.String(), "SECRET") {
		t.Errorf("logs in the list: %s", rec.Body)
	}
	var all []CrashLogEntry
	get(t, h, "/api/crashlogs", &all)
	if len(all) != 3 || all[0].UID != "uid-2" || !all[0].HasLogs || all[0].ExitCode != 137 || all[0].Namespace != "shop" {
		t.Errorf("all: %+v", all)
	}
	var shop []CrashLogEntry
	get(t, h, "/api/crashlogs?namespace=shop&limit=1", &shop)
	if len(shop) != 1 || shop[0].UID != "uid-2" {
		t.Errorf("shop: %+v", shop)
	}
	if rec := get(t, h, "/api/crashlogs?owner=Deployment/web", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("owner without namespace: %d", rec.Code)
	}
	var web []CrashLogEntry
	get(t, h, "/api/crashlogs?namespace=shop&owner=Deployment/web", &web)
	if len(web) != 1 || web[0].UID != "uid-0" || web[0].Owner != "Deployment/web" {
		t.Errorf("owner: %+v", web)
	}
	if rec := get(t, h, "/api/crashlogs?limit=0", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("limit 0: %d", rec.Code)
	}
}

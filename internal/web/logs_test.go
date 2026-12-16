package web

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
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
				{Name: "setup", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}},
				{Name: "proxy", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "app", RestartCount: 2,
					State:                corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
					LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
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
	get(t, h, "/api/objects/uid-web/logs?container=app&previous=1", &prev)
	if !prev.Previous || prev.Lines != defaultLogLines || len(asked) != 2 || !asked[1].Previous {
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

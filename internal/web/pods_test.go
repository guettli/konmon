package web

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestToPod(t *testing.T) {
	for _, tc := range []struct {
		name, pod             string
		status, last, owner   string
		ready, restarts, cont int
	}{
		{
			name: "crash loop after an OOM kill",
			pod: `{"spec":{"containers":[{"name":"app"},{"name":"side"}]},"status":{"phase":"Running","containerStatuses":[
				{"name":"app","ready":false,"restartCount":5,"state":{"waiting":{"reason":"CrashLoopBackOff"}},
				 "lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"finishedAt":"2026-10-24T11:00:00Z"}}},
				{"name":"side","ready":true,"restartCount":1}]}}`,
			status: "CrashLoopBackOff", last: "OOMKilled (exit 137)", ready: 1, restarts: 6, cont: 2,
		},
		{
			name:   "completed job pod",
			pod:    `{"spec":{"containers":[{"name":"job"}]},"status":{"phase":"Succeeded","containerStatuses":[{"name":"job","state":{"terminated":{"reason":"Completed","exitCode":0}}}]}}`,
			status: "Completed", cont: 1,
		},
		{
			name:   "evicted",
			pod:    `{"spec":{"containers":[{"name":"app"}]},"status":{"phase":"Failed","reason":"Evicted"}}`,
			status: "Evicted", cont: 1,
		},
		{
			name:   "terminating",
			pod:    `{"metadata":{"deletionTimestamp":"2026-10-24T11:00:00Z"},"spec":{"containers":[{"name":"app"}]},"status":{"phase":"Running"}}`,
			status: "Terminating", cont: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p corev1.Pod
			if err := json.Unmarshal([]byte(tc.pod), &p); err != nil {
				t.Fatal(err)
			}
			got := toPod(store.ObjectRow{}, &p)
			if got.Status != tc.status || got.LastTermination != tc.last || got.Ready != tc.ready ||
				int(got.Restarts) != tc.restarts || got.Containers != tc.cont {
				t.Errorf("got %+v", got)
			}
		})
	}
}

func TestPodsAPI(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		ref := store.ObjectRef{GVR: pods, Kind: "Pod", Namespace: "shop", Name: "web-abc-x1", UID: "uid-p"}
		obj := `{"metadata":{"name":"web-abc-x1","labels":{"pod-template-hash":"abc"},
			"ownerReferences":[{"kind":"ReplicaSet","name":"web-abc","uid":"rs","controller":true}]},
			"spec":{"nodeName":"n1","containers":[{"name":"app"}]},"status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true}]}}`
		if _, err := tx.UpsertObject(ref, "1", "h", []byte(obj), false, t0); err != nil {
			return err
		}
		other := store.ObjectRef{GVR: pods, Kind: "Pod", Namespace: "other", Name: "debug", UID: "uid-d"}
		_, err := tx.UpsertObject(other, "1", "h", []byte(`{"spec":{"containers":[{"name":"sh"}]},"status":{"phase":"Pending"}}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	var got []Pod
	get(t, h, "/api/pods", &got)
	if len(got) != 2 || got[1].Owner != "Deployment/web" || got[1].Node != "n1" || got[1].Ready != 1 || got[0].Owner != "" || got[0].Status != "Pending" {
		t.Errorf("got %+v", got)
	}
	get(t, h, "/api/pods?namespace=shop", &got)
	if len(got) != 1 {
		t.Errorf("namespace: %+v", got)
	}
}

func TestMarkReboots(t *testing.T) {
	at := t0
	pods := []Pod{{Node: "n1", LastTerminatedAt: at}, {Node: "n1", LastTerminatedAt: at.Add(-time.Hour)}, {Node: "n2", LastTerminatedAt: at}}
	markReboots(pods, map[string][]store.NodeBoot{"uid-n1": {{Node: "n1", FirstSeen: at.Add(5 * time.Minute), Reboot: true}}})
	if !pods[0].ByReboot || pods[1].ByReboot || pods[2].ByReboot {
		t.Errorf("got %+v", pods)
	}
}

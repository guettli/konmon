package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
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
				{"name":"side","ready":true,"restartCount":1,"state":{"running":{}}}]}}`,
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
			name: "init container in a crash loop",
			pod: `{"spec":{"initContainers":[{"name":"wait"},{"name":"migrate"}],"containers":[{"name":"app"}]},"status":{"phase":"Pending",
				"initContainerStatuses":[{"name":"wait","state":{"terminated":{"exitCode":0}}},{"name":"migrate","restartCount":3,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}],
				"containerStatuses":[{"name":"app","state":{"waiting":{"reason":"PodInitializing"}}}]}}`,
			status: "Init:CrashLoopBackOff", restarts: 3, cont: 1,
		},
		{
			name: "second init container running",
			pod: `{"spec":{"initContainers":[{"name":"a"},{"name":"b"}],"containers":[{"name":"app"}]},"status":{"phase":"Pending",
				"initContainerStatuses":[{"name":"a","state":{"terminated":{"exitCode":0}}},{"name":"b","state":{"running":{}}}]}}`,
			status: "Init:1/2", cont: 1,
		},
		{
			name: "a sidecar counts as a container",
			pod: `{"spec":{"initContainers":[{"name":"proxy","restartPolicy":"Always"}],"containers":[{"name":"app"}]},"status":{"phase":"Running",
				"conditions":[{"type":"Initialized","status":"True"}],
				"initContainerStatuses":[{"name":"proxy","started":true,"ready":true,"restartCount":2,"state":{"running":{}}}],
				"containerStatuses":[{"name":"app","ready":true,"state":{"running":{}}}]}}`,
			status: "Running", ready: 2, cont: 2, restarts: 2,
		},
		{
			name: "one container completed, the other runs",
			pod: `{"spec":{"containers":[{"name":"job"},{"name":"app"}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],
				"containerStatuses":[{"name":"job","state":{"terminated":{"reason":"Completed"}}},{"name":"app","ready":true,"state":{"running":{}}}]}}`,
			status: "Running", ready: 1, cont: 2,
		},
		{
			name:   "node lost",
			pod:    `{"metadata":{"deletionTimestamp":"2026-10-24T11:00:00Z"},"spec":{"containers":[{"name":"app"}]},"status":{"phase":"Running","reason":"NodeLost"}}`,
			status: "Unknown", cont: 1,
		},
		{
			name:   "a deleted completed pod stays completed",
			pod:    `{"metadata":{"deletionTimestamp":"2026-10-24T11:00:00Z"},"spec":{"containers":[{"name":"job"}]},"status":{"phase":"Succeeded","containerStatuses":[{"name":"job","state":{"terminated":{"reason":"Completed"}}}]}}`,
			status: "Completed", cont: 1,
		},
		{
			name: "the newer termination wins",
			pod: `{"spec":{"containers":[{"name":"app"}]},"status":{"phase":"Running","containerStatuses":[{"name":"app","restartCount":1,
				"state":{"terminated":{"reason":"Error","exitCode":2,"finishedAt":"2026-10-24T12:00:00Z"}},
				"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"finishedAt":"2026-10-24T10:00:00Z"}}}]}}`,
			status: "Error", last: "Error (exit 2)", restarts: 1, cont: 1,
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
			"spec":{"nodeName":"n1","containers":[{"name":"app"}]},"status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true,"state":{"running":{}}}]}}`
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
	get(t, h, "/api/pods?owner=Deployment/web", &got)
	if len(got) != 1 || got[0].Name != "web-abc-x1" {
		t.Errorf("owner: %+v", got)
	}
	get(t, h, "/api/pods?owner=ReplicaSet/web-abc", &got)
	if len(got) != 1 {
		t.Errorf("direct controller: %+v", got)
	}
	get(t, h, "/api/pods?selector=pod-template-hash%3Dabc", &got)
	if len(got) != 1 {
		t.Errorf("selector: %+v", got)
	}
	get(t, h, "/api/pods?selector=pod-template-hash%3Dother", &got)
	if len(got) != 0 {
		t.Errorf("selector, no match: %+v", got)
	}
	if rec := get(t, h, "/api/pods?selector=a%3D%3D%3D", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad selector: %d", rec.Code)
	}
}

func TestMarkReboots(t *testing.T) {
	at := t0
	pods := []Pod{{Node: "n1", LastTerminatedAt: at}, {Node: "n1", LastTerminatedAt: at.Add(-time.Hour)}, {Node: "n2", LastTerminatedAt: at}, {Node: "n1", LastTerminatedAt: at.Add(7 * time.Minute)}}
	markReboots(pods, map[string][]store.NodeBoot{"uid-n1": {{Node: "n1", FirstSeen: at.Add(5 * time.Minute), Reboot: true}}})
	if !pods[0].ByReboot || pods[1].ByReboot || pods[2].ByReboot || !pods[3].ByReboot {
		t.Errorf("got %+v", pods)
	}
}

func TestNodeAPI(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	nodes := schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		node := `{"status":{"allocatable":{"cpu":"4","memory":"8Gi","pods":"110"}}}`
		if _, err := tx.UpsertObject(store.ObjectRef{GVR: nodes, Kind: "Node", Name: "n1", UID: "uid-n1"}, "1", "h", []byte(node), false, t0); err != nil {
			return err
		}
		for i, phase := range []string{"Running", "Succeeded", "Running"} {
			nodeName := "n1"
			if i == 2 {
				nodeName = "n10" // a prefix of no other node: not counted
			}
			obj := `{"spec":{"nodeName":"` + nodeName + `","containers":[{"name":"a","resources":{"requests":{"cpu":"500m","memory":"1Gi"}}}]},"status":{"phase":"` + phase + `"}}`
			ref := store.ObjectRef{GVR: pods, Kind: "Pod", Namespace: "ns", Name: "p" + strconv.Itoa(i), UID: "uid-p" + strconv.Itoa(i)}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(obj), false, t0); err != nil {
				return err
			}
		}
		return tx.AddNodeBoots(t0, []store.NodeBoot{{NodeUID: "uid-n1", Node: "n1", BootID: "b2", Reboot: true}})
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	var n NodeSummary
	get(t, h, "/api/nodes/n1", &n)
	if n.AllocatableCPU != 4 || n.RequestedCPU != 0.5 || n.RequestedMemory != 1<<30 || n.Pods != 1 || n.AllocatablePods != 110 || len(n.Reboots) != 1 {
		t.Errorf("got %+v", n)
	}
	var list []Pod
	get(t, h, "/api/pods?node=n1", &list)
	if len(list) != 2 {
		t.Errorf("pods of n1: %+v", list)
	}
	if rec := get(t, h, "/api/nodes/nope", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing node: %d", rec.Code)
	}
}

func TestNodesAPI(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	nodes := schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for i, n := range []string{
			`{"metadata":{"labels":{"node-role.kubernetes.io/control-plane":""}},"spec":{"taints":[{"key":"k","effect":"NoSchedule"}]},
			  "status":{"allocatable":{"cpu":"4","memory":"8Gi","pods":"110"},"nodeInfo":{"kubeletVersion":"v1.36.1"},
			  "conditions":[{"type":"Ready","status":"True"},{"type":"MemoryPressure","status":"False"}]}}`,
			`{"spec":{"unschedulable":true},"status":{"allocatable":{"cpu":"2"},"conditions":[{"type":"Ready","status":"False"},{"type":"DiskPressure","status":"True"}]}}`,
			`{"metadata":{"labels":{"kubernetes.io/role":"node"}},"status":{"conditions":[{"type":"NetworkUnavailable","status":"True"},{"type":"EtcdIsVoter","status":"True"}]}}`,
		} {
			name := "n" + strconv.Itoa(i+1)
			if _, err := tx.UpsertObject(store.ObjectRef{GVR: nodes, Kind: "Node", Name: name, UID: "uid-" + name}, "1", "h", []byte(n), false, t0); err != nil {
				return err
			}
		}
		for i, phase := range []string{"Running", "Succeeded", "Running"} {
			node := "n1"
			if i == 2 {
				node = "gone" // a Node which is not stored
			}
			obj := `{"spec":{"nodeName":"` + node + `","containers":[{"name":"a","resources":{"requests":{"cpu":"1"}}}]},"status":{"phase":"` + phase + `"}}`
			ref := store.ObjectRef{GVR: pods, Kind: "Pod", Namespace: "ns", Name: "p" + strconv.Itoa(i), UID: "uid-p" + strconv.Itoa(i)}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(obj), false, t0); err != nil {
				return err
			}
		}
		return tx.AddNodeBoots(t0, []store.NodeBoot{{NodeUID: "uid-n1", Node: "n1", BootID: "b", Reboot: true}})
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []NodeRow
	get(t, (&Server{Store: st}).Handler(), "/api/nodes", &got)
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	n1, n2, n3 := got[0], got[1], got[2]
	if n3.Ready != "Unknown" || !slices.Equal(n3.Problems, []string{"NetworkUnavailable"}) || !slices.Equal(n3.Roles, []string{"node"}) {
		t.Errorf("n3: %+v", n3)
	}
	if n1.Ready != "True" || len(n1.Problems) != 0 || n1.RequestedCPU != 1 || n1.Pods != 1 || n1.AllocatableCPU != 4 ||
		n1.Kubelet != "v1.36.1" || n1.Roles[0] != "control-plane" || n1.Taints[0] != "k:NoSchedule" || !n1.LastReboot.Equal(t0) {
		t.Errorf("n1: %+v", n1)
	}
	if n2.Ready != "False" || n2.Problems[0] != "DiskPressure" || !n2.Unschedulable || n2.Pods != 0 {
		t.Errorf("n2: %+v", n2)
	}
}

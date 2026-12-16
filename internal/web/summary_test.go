package web

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/labels"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/guettli/konmon/internal/store"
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

func TestAutoscalerStatus(t *testing.T) {
	hpa := `{"spec":{"scaleTargetRef":{"kind":"Deployment","name":"web"},"minReplicas":2,"maxReplicas":5,"metrics":[
		{"type":"Resource","resource":{"name":"cpu","target":{"type":"Utilization","averageUtilization":70}}},
		{"type":"Pods","pods":{"metric":{"name":"rps"},"target":{"type":"AverageValue","averageValue":"100"}}}]},
		"status":{"currentReplicas":5,"desiredReplicas":5,"currentMetrics":[
		{"type":"Resource","resource":{"name":"cpu","current":{"averageUtilization":95}}}]}}`
	hs := autoscalerStatus("horizontalpodautoscalers.autoscaling", []byte(hpa))
	if hs == nil || hs.Target != "Deployment/web" || hs.Min != 2 || hs.Max != 5 || !hs.AtMax ||
		!slices.Equal(hs.Metrics, []string{"cpu 95% of 70%", "rps ? of 100"}) {
		t.Errorf("got %+v", hs)
	}
	if autoscalerStatus("deployments.apps", []byte(hpa)) != nil {
		t.Error("a Deployment is no HPA")
	}
}

func TestRolloutStatus(t *testing.T) {
	ro := `{"metadata":{"generation":3},"spec":{"replicas":4,"strategy":{"canary":{"steps":[{"setWeight":20},{"pause":{}},{"setWeight":60}]}}},
		"status":{"observedGeneration":"3","readyReplicas":4,"updatedReplicas":1,"availableReplicas":4,"phase":"Paused","currentStepIndex":1,
		"conditions":[{"type":"Progressing","status":"Unknown","reason":"RolloutPaused"}]}}`
	ws := workloadStatus("rollouts.argoproj.io", []byte(ro))
	if ws == nil || ws.Desired != 4 || ws.Updated != 1 || ws.Phase != "Paused" || ws.Step != "2 of 3" || ws.Problems != nil || ws.Stale {
		t.Errorf("got %+v", ws)
	}
	aborted := `{"spec":{"replicas":1},"status":{"phase":"Degraded","abort":true,"message":"metric failed"}}`
	if ws := workloadStatus("rollouts.argoproj.io", []byte(`{"status":{"abort":true}}`)); ws == nil || !slices.Equal(ws.Problems, []string{"aborted"}) {
		t.Errorf("aborted without message: %+v", ws)
	}
	if ws := workloadStatus("rollouts.argoproj.io", []byte(aborted)); ws == nil || !slices.Equal(ws.Problems, []string{"aborted: metric failed"}) {
		t.Errorf("aborted: %+v", ws)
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

func TestIngressRules(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "services"}, Kind: "Service", Namespace: "shop", Name: "web", UID: "uid-svc"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		_, err := tx.UpsertObject(svc, "1", "h", []byte(`{"spec":{"ports":[{"name":"http","port":80}]}}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	ing := `{"spec":{"defaultBackend":{"service":{"name":"web","port":{"number":80}}},"rules":[{"host":"shop.example","http":{"paths":[
		{"path":"/","backend":{"service":{"name":"web","port":{"name":"http"}}}},
		{"path":"/api","backend":{"service":{"name":"api","port":{"number":8080}}}},
		{"path":"/old","backend":{"service":{"name":"web","port":{"number":8080}}}},
		{"path":"/static","backend":{"resource":{"kind":"StorageBucket","name":"assets"}}}]}}]}}`
	rules, err := (&Server{Store: st}).ingressRules(ctx, "shop", []byte(ing))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(rules))
	for _, r := range rules {
		got = append(got, strings.Join([]string{r.Host, r.Path, r.Service, r.Port, r.ServiceUID, r.Resource, r.Problem}, "|"))
	}
	want := []string{
		"*|default|web|80|uid-svc||",
		"shop.example|/|web|http|uid-svc||",
		"shop.example|/api|api|8080|||no Service api",
		"shop.example|/old|web|8080|uid-svc||web has no port 8080",
		"shop.example|/static||||StorageBucket/assets|",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	// No Service stored in the namespace: nothing judged.
	rules, err = (&Server{Store: st}).ingressRules(ctx, "other", []byte(ing))
	if err != nil || rules[2].Problem != "" {
		t.Errorf("other namespace: %+v %v", rules, err)
	}
}

func TestLanding(t *testing.T) {
	var p corev1.Pod
	if err := json.Unmarshal([]byte(`{"spec":{
		"initContainers":[{"name":"proxy","restartPolicy":"Always","ports":[{"name":"admin","containerPort":9901}]}],
		"containers":[{"name":"app","ports":[{"name":"http","containerPort":8080},{"name":"dns","containerPort":53,"protocol":"UDP"}]}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		target   intstr.IntOrString
		protocol string
		want     string
	}{
		{intstr.FromString("http"), "TCP", "8080 (app/http)"},
		{intstr.FromString("admin"), "TCP", "9901 (proxy/admin)"},
		{intstr.FromString("dns"), "TCP", ""}, // UDP only
		{intstr.FromString("dns"), "UDP", "53 (app/dns)"},
		{intstr.FromInt32(8080), "TCP", "8080 (app/http)"},
		{intstr.FromInt32(9999), "TCP", "9999 (not declared)"},
		{intstr.FromString("nope"), "TCP", ""},
	} {
		if got := landing(&p, tc.target, tc.protocol); got != tc.want {
			t.Errorf("%s/%s: got %q, want %q", tc.target.String(), tc.protocol, got, tc.want)
		}
	}
}

func TestVolumeClaim(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	pvc := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}, Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data", UID: "uid-pvc"}
	pv := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumes"}, Kind: "PersistentVolume", Name: "pv-1", UID: "uid-pv"}
	pvcJSON := `{"spec":{"volumeName":"pv-1","storageClassName":"fast","accessModes":["ReadWriteOnce"],"resources":{"requests":{"storage":"1Gi"}}},
		"status":{"phase":"Bound","capacity":{"storage":"2Gi"}}}`
	pvJSON := `{"spec":{"claimRef":{"namespace":"shop","name":"data","uid":"uid-pvc"},"persistentVolumeReclaimPolicy":"Retain","capacity":{"storage":"2Gi"}},
		"status":{"phase":"Bound"}}`
	err = st.Update(ctx, func(tx *store.Tx) error {
		if _, err := tx.UpsertObject(pvc, "1", "h", []byte(pvcJSON), false, t0); err != nil {
			return err
		}
		_, err := tx.UpsertObject(pv, "1", "h", []byte(pvJSON), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}
	vc, err := s.volumeClaim(ctx, "persistentvolumeclaims", []byte(pvcJSON))
	if err != nil || vc == nil || vc.Phase != "Bound" || vc.Other != "pv-1" || vc.OtherUID != "uid-pv" || vc.Requested != "1Gi" || vc.Capacity != "2Gi" || vc.StorageClass != "fast" {
		t.Errorf("pvc: %+v %v", vc, err)
	}
	vc, err = s.volumeClaim(ctx, "persistentvolumes", []byte(pvJSON))
	if err != nil || vc == nil || vc.Other != "shop/data" || vc.OtherUID != "uid-pvc" || vc.ReclaimPolicy != "Retain" {
		t.Errorf("pv: %+v %v", vc, err)
	}
	// A claim of another UID (the PVC was re-created): not linked.
	vc, _ = s.volumeClaim(ctx, "persistentvolumes", []byte(`{"spec":{"claimRef":{"namespace":"shop","name":"data","uid":"old"}}}`))
	if vc == nil || vc.OtherUID != "" || !vc.StaleClaim {
		t.Errorf("old claim: %+v", vc)
	}
	vc, _ = s.volumeClaim(ctx, "persistentvolumeclaims", []byte(`{"spec":{"storageClassName":""},"status":{"phase":"Pending",
		"conditions":[{"type":"FileSystemResizePending","status":"True"}]}}`))
	if vc == nil || !vc.NoClass || !vc.Resizing {
		t.Errorf("no class, resizing: %+v", vc)
	}
}

func TestPodInfo(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	node := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "nodes"}, Kind: "Node", Name: "n1", UID: "uid-n1"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		_, err := tx.UpsertObject(node, "1", "h", []byte(`{}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	pod := `{"metadata":{"deletionTimestamp":"2026-01-02T00:00:00Z"},"spec":{"nodeName":"n1","priorityClassName":"high"},"status":{"phase":"Failed","reason":"Evicted",
		"message":"The node was low on resource: memory.","podIP":"10.0.0.5","qosClass":"BestEffort","startTime":"2026-01-01T00:00:00Z"}}`
	pi, err := (&Server{Store: st}).podInfo(ctx, []byte(pod))
	if err != nil || pi.Phase != "Failed" || pi.Reason != "Evicted" || pi.NodeUID != "uid-n1" || pi.IP != "10.0.0.5" ||
		pi.QOSClass != "BestEffort" || pi.Priority != "high" || pi.Started.IsZero() || pi.Message == "" || pi.Terminating.IsZero() {
		t.Errorf("got %+v %v", pi, err)
	}
}

func TestServiceInfo(t *testing.T) {
	lb := `{"spec":{"type":"LoadBalancer","clusterIP":"10.0.0.1","sessionAffinity":"ClientIP"},"status":{"loadBalancer":{}}}`
	si := serviceInfo("services", []byte(lb))
	if si == nil || si.Type != "LoadBalancer" || !si.Pending || si.SessionAffinity != "ClientIP" {
		t.Errorf("lb: %+v", si)
	}
	ready := `{"spec":{"type":"LoadBalancer"},"status":{"loadBalancer":{"ingress":[{"ip":"1.2.3.4"},{"hostname":"lb.example"}]}}}`
	if si := serviceInfo("services", []byte(ready)); si == nil || si.Pending || !slices.Equal(si.External, []string{"1.2.3.4", "lb.example"}) {
		t.Errorf("ready: %+v", si)
	}
	if si := serviceInfo("services", []byte(`{"spec":{}}`)); si == nil || si.Type != "ClusterIP" {
		t.Errorf("default: %+v", si)
	}
	headless := `{"spec":{"clusterIP":"None","clusterIPs":["None"]}}`
	if si := serviceInfo("services", []byte(headless)); si == nil || si.ClusterIP != "None" {
		t.Errorf("headless: %+v", si)
	}
	dual := `{"spec":{"clusterIP":"10.0.0.1","clusterIPs":["10.0.0.1","fd00::1"],"externalIPs":["5.6.7.8"]}}`
	if si := serviceInfo("services", []byte(dual)); si == nil || si.ClusterIP != "10.0.0.1, fd00::1" || !slices.Equal(si.External, []string{"5.6.7.8"}) {
		t.Errorf("dual: %+v", si)
	}
	ext := `{"spec":{"type":"ExternalName","externalName":"db.example"}}`
	if si := serviceInfo("services", []byte(ext)); si == nil || !slices.Equal(si.External, []string{"db.example"}) || si.Pending {
		t.Errorf("externalName: %+v", si)
	}
	if serviceInfo("pods", []byte(`{}`)) != nil {
		t.Error("a Pod is no Service")
	}
}

func TestDisruptionBudget(t *testing.T) {
	pdb := `{"metadata":{"generation":2},"spec":{"minAvailable":2,"unhealthyPodEvictionPolicy":"AlwaysAllow","selector":{"matchLabels":{"app":"web"},
		"matchExpressions":[{"key":"tier","operator":"In","values":["a","b"]}]}},
		"status":{"observedGeneration":1,"expectedPods":3,"currentHealthy":2,"desiredHealthy":2,"disruptionsAllowed":0}}`
	db := disruptionBudget(pdbResource, []byte(pdb))
	if db == nil || db.Expected != 3 || db.CurrentHealthy != 2 || db.DesiredHealthy != 2 || db.DisruptionsAllowed != 0 ||
		db.MinAvailable != "2" || db.MaxUnavailable != "" || db.UnhealthyPodEvictionPolicy != "AlwaysAllow" || !db.Stale {
		t.Errorf("pdb: %+v", db)
	}
	failed := `{"status":{"conditions":[{"type":"DisruptionAllowed","status":"False","reason":"SyncFailed","message":"found no controllers"}]}}`
	if db := disruptionBudget(pdbResource, []byte(failed)); db == nil || db.Problem != "SyncFailed: found no controllers" {
		t.Errorf("failed: %+v", db)
	}
	short := `{"status":{"conditions":[{"type":"DisruptionAllowed","status":"False","reason":"InsufficientPods"}]}}`
	if db := disruptionBudget(pdbResource, []byte(short)); db == nil || db.Problem != "" {
		t.Errorf("insufficient: %+v", db)
	}
	if disruptionBudget("services", []byte(`{}`)) != nil {
		t.Error("a Service is no PDB")
	}
	if sel, all, ok := podSelector(pdbResource, []byte(pdb)); !ok || all || sel != "app=web,tier in (a,b)" {
		t.Errorf("selector: %q %v %v", sel, all, ok)
	}
	if sel, all, ok := podSelector(pdbResource, []byte(`{"spec":{"selector":{}}}`)); !ok || !all || sel != "" {
		t.Errorf("empty: %q %v %v", sel, all, ok)
	}
	// What /api/pods?selector= parses back.
	exprs := `{"spec":{"selector":{"matchExpressions":[{"key":"a","operator":"NotIn","values":["x","y"]},{"key":"b","operator":"Exists"},{"key":"c","operator":"DoesNotExist"}]}}}`
	sel, _, _ := podSelector(pdbResource, []byte(exprs))
	if parsed, err := labels.Parse(sel); err != nil || parsed.String() != sel ||
		!parsed.Matches(labels.Set{"a": "z", "b": ""}) || parsed.Matches(labels.Set{"a": "x", "b": ""}) || parsed.Matches(labels.Set{"b": "", "c": ""}) {
		t.Errorf("expressions: %q %v", sel, err)
	}
	if _, _, ok := podSelector(pdbResource, []byte(`{"spec":{}}`)); ok {
		t.Error("no selector selects no Pod")
	}
	if sel, _, ok := podSelector("services", []byte(`{"spec":{"selector":{"app":"web"}}}`)); !ok || sel != "app=web" {
		t.Errorf("service: %q %v", sel, ok)
	}
	if _, _, ok := podSelector("services", []byte(`{"spec":{"type":"ExternalName","selector":{"app":"web"}}}`)); ok {
		t.Error("ExternalName")
	}
}

func TestPodSelectorNetworkPolicy(t *testing.T) {
	if sel, all, ok := podSelector(netpolResource, []byte(`{"spec":{"podSelector":{"matchLabels":{"role":"db"}}}}`)); !ok || all || sel != "role=db" {
		t.Errorf("netpol: %q %v %v", sel, all, ok)
	}
	if sel, all, ok := podSelector(netpolResource, []byte(`{"spec":{"podSelector":{}}}`)); !ok || !all || sel != "" {
		t.Errorf("netpol all: %q %v %v", sel, all, ok)
	}
	if _, _, ok := podSelector("networkpolicies", []byte(`{"spec":{"podSelector":{}}}`)); ok {
		t.Error("another group")
	}
}

func TestCRDInfo(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	gvr := schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, name := range []string{"a", "b", "c"} {
			ref := store.ObjectRef{GVR: gvr, Kind: "Widget", Namespace: "shop", Name: name, UID: "uid-" + name}
			if _, err := tx.UpsertObject(ref, "1", "h", []byte(`{}`), false, t0); err != nil {
				return err
			}
		}
		return tx.MarkDeleted("uid-c", t0.Add(time.Minute))
	})
	if err != nil {
		t.Fatal(err)
	}
	crd := `{"spec":{"group":"example.com","scope":"Namespaced","names":{"plural":"widgets","kind":"Widget"},"versions":[
		{"name":"v1","served":true,"storage":true},
		{"name":"v1beta1","served":true,"deprecated":true,"deprecationWarning":"use v1"},
		{"name":"v1alpha1","served":false}]},
		"status":{"storedVersions":["v1alpha1","v1beta1","v1"]}}`
	info, err := (&Server{Store: st}).crdInfo(ctx, crdResource, []byte(crd))
	if err != nil || info == nil {
		t.Fatal(info, err)
	}
	if info.Kind != "Widget" || info.Resource != "widgets.example.com" || info.Scope != "Namespaced" || info.Objects != 2 ||
		len(info.Versions) != 3 || info.Versions[1].Warning != "use v1" ||
		!slices.Equal(info.Migrate, []string{"v1alpha1", "v1beta1"}) || !slices.Equal(info.NotServed, []string{"v1alpha1"}) {
		t.Errorf("%+v", info)
	}
	// Not decodable: a summary without objects.
	if info, err := (&Server{Store: st}).crdInfo(ctx, crdResource, []byte(`[`)); err != nil || info == nil || info.Objects != 0 || len(info.Migrate) != 0 {
		t.Errorf("broken: %+v %v", info, err)
	}
	if info, err := (&Server{Store: st}).crdInfo(ctx, "services", []byte(crd)); info != nil || err != nil {
		t.Errorf("a Service: %+v %v", info, err)
	}
}

func TestWebhooks(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		ref := store.ObjectRef{GVR: schema.GroupVersionResource{Version: "v1", Resource: "services"}, Kind: "Service", Namespace: "cert-manager", Name: "webhook", UID: "uid-svc"}
		_, err := tx.UpsertObject(ref, "1", "h", []byte(`{}`), false, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := `{"webhooks":[
		{"name":"a.example","clientConfig":{"service":{"namespace":"cert-manager","name":"webhook","path":"/validate"}},
		 "rules":[{"operations":["CREATE","UPDATE"],"apiGroups":["","apps"],"apiVersions":["v1"],"resources":["pods","deployments"],"scope":"Namespaced"}],
		 "namespaceSelector":{"matchExpressions":[{"key":"control-plane","operator":"DoesNotExist"}]},"objectSelector":{},
		 "sideEffects":"None","matchConditions":[{"name":"x","expression":"true"}]},
		{"name":"b.example","clientConfig":{"url":"https://hook.example/m"},"failurePolicy":"Ignore","timeoutSeconds":3,
		 "reinvocationPolicy":"IfNeeded","rules":[{"operations":["*"],"apiGroups":["*"],"apiVersions":["*"],"resources":["*/*"],"scope":"*"}]},
		{"name":"c.example","clientConfig":{"service":{"namespace":"gone","name":"svc","port":8443}},"reinvocationPolicy":"Never"}]}`
	hooks, err := (&Server{Store: st}).webhooks(ctx, mutatingResource, []byte(cfg))
	if err != nil || len(hooks) != 3 {
		t.Fatal(hooks, err)
	}
	a, b, c := hooks[0], hooks[1], hooks[2]
	if a.Service != "cert-manager/webhook:443/validate" || a.ServiceUID != "uid-svc" || a.FailurePolicy != "Fail" || a.Timeout != 10 ||
		!slices.Equal(a.Rules, []string{"CREATE,UPDATE core,apps/v1 pods,deployments (Namespaced)"}) ||
		a.NamespaceSelector != "!control-plane" || a.ObjectSelector != "" || a.MatchConditions != 1 || a.SideEffects != "None" {
		t.Errorf("a: %+v", a)
	}
	if b.URL != "https://hook.example/m" || b.Service != "" || b.FailurePolicy != "Ignore" || b.Timeout != 3 || b.Reinvocation != "IfNeeded" ||
		!slices.Equal(b.Rules, []string{"* */* */*"}) {
		t.Errorf("b: %+v", b)
	}
	if c.Service != "gone/svc:8443" || c.ServiceUID != "" || c.Reinvocation != "" || len(c.Rules) != 0 {
		t.Errorf("c: %+v", c)
	}
	validating := `{"webhooks":[{"name":"v.example","matchPolicy":"Exact","clientConfig":{},
		"rules":[{"operations":["DELETE"],"apiGroups":[""],"apiVersions":["v1"],"resources":["namespaces"]}]}]}`
	vh, err := (&Server{Store: st}).webhooks(ctx, validatingResource, []byte(validating))
	if err != nil || len(vh) != 1 || vh[0].Service != "" || vh[0].URL != "" || vh[0].Reinvocation != "" ||
		!slices.Equal(vh[0].Rules, []string{"DELETE core/v1 namespaces (exact)"}) {
		t.Errorf("validating: %+v %v", vh, err)
	}
	if got := groupsVersions(nil, []string{"v1"}); got != "(none)/v1" {
		t.Errorf("no groups: %q", got)
	}
	if hooks, err := (&Server{Store: st}).webhooks(ctx, "services", []byte(cfg)); hooks != nil || err != nil {
		t.Error("a Service")
	}
}

func TestStatefulClaims(t *testing.T) {
	sts := `{"spec":{"replicas":2,"ordinals":{"start":1},"volumeClaimTemplates":[{"metadata":{"name":"data"}},{"metadata":{"name":"logs"}}]}}`
	c := statefulClaims("statefulsets.apps", []byte(sts))
	if c == nil || c.Replicas != 2 || c.Start != 1 || !slices.Equal(c.Templates, []string{"data", "logs"}) {
		t.Errorf("%+v", c)
	}
	// replicas unset: 1.
	if c := statefulClaims("statefulsets.apps", []byte(`{"spec":{"volumeClaimTemplates":[{"metadata":{"name":"data"}}]}}`)); c == nil || c.Replicas != 1 {
		t.Errorf("default: %+v", c)
	}
	if statefulClaims("statefulsets.apps", []byte(`{"spec":{}}`)) != nil || statefulClaims("deployments.apps", []byte(sts)) != nil {
		t.Error("no templates, a Deployment")
	}
}

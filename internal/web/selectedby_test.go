package web

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/store"
)

func TestSelectedBy(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	gvr := func(group, resource string) schema.GroupVersionResource {
		return schema.GroupVersionResource{Group: group, Version: "v1", Resource: resource}
	}
	objects := []struct {
		gvr                 schema.GroupVersionResource
		kind, ns, name, uid string
		body                string
	}{
		{gvr("apps", "deployments"), "Deployment", "shop", "web", "uid-dep", `{"spec":{"template":{"metadata":{"labels":{"app":"web","tier":"front"}}}}}`},
		{gvr("", "pods"), "Pod", "shop", "web-1", "uid-pod", `{"metadata":{"labels":{"app":"web","tier":"front","pod-template-hash":"abc"}}}`},
		{gvr("batch", "cronjobs"), "CronJob", "shop", "backup", "uid-cron", `{"spec":{"jobTemplate":{"spec":{"template":{"metadata":{"labels":{"app":"backup"}}}}}}}`},
		{gvr("", "services"), "Service", "shop", "web", "uid-svc", `{"spec":{"selector":{"app":"web"}}}`},
		{gvr("", "services"), "Service", "shop", "hashed", "uid-svc2", `{"spec":{"selector":{"pod-template-hash":"abc"}}}`},
		{gvr("", "services"), "Service", "shop", "manual", "uid-svc3", `{"spec":{}}`},
		{gvr("", "services"), "Service", "other", "web", "uid-svc4", `{"spec":{"selector":{"app":"web"}}}`},
		{gvr("policy", "poddisruptionbudgets"), "PodDisruptionBudget", "shop", "web", "uid-pdb", `{"spec":{"selector":{"matchExpressions":[{"key":"tier","operator":"In","values":["front"]}]}}}`},
		{gvr("policy", "poddisruptionbudgets"), "PodDisruptionBudget", "shop", "none", "uid-pdb2", `{"spec":{}}`},
		{gvr("networking.k8s.io", "networkpolicies"), "NetworkPolicy", "shop", "deny-all", "uid-np", `{"spec":{"podSelector":{}}}`},
		{
			gvr("autoscaling", "horizontalpodautoscalers"), "HorizontalPodAutoscaler", "shop", "web", "uid-hpa",
			`{"spec":{"scaleTargetRef":{"apiVersion":"apps/v1","kind":"Deployment","name":"web"},"minReplicas":2,"maxReplicas":5}}`,
		},
		// Another group: not this Deployment.
		{
			gvr("autoscaling", "horizontalpodautoscalers"), "HorizontalPodAutoscaler", "shop", "rollout", "uid-hpa2",
			`{"spec":{"scaleTargetRef":{"apiVersion":"argoproj.io/v1alpha1","kind":"Deployment","name":"web"},"maxReplicas":5}}`,
		},
	}
	err = st.Update(ctx, func(tx *store.Tx) error {
		for _, o := range objects {
			ref := store.ObjectRef{GVR: o.gvr, Kind: o.kind, Namespace: o.ns, Name: o.name, UID: o.uid}
			if _, err := tx.UpsertObject(ref, "1", o.uid, []byte(o.body), false, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st}).Handler()
	lines := func(uid string) (selectedBy, []string) {
		var r selectedBy
		get(t, h, "/api/objects/"+uid+"/selectedby", &r)
		got := make([]string, 0, len(r.Users))
		for _, u := range r.Users {
			got = append(got, u.Kind+"/"+u.Name+": "+strings.Join(u.How, ", "))
		}
		return r, got
	}
	r, got := lines("uid-dep")
	want := []string{
		"HorizontalPodAutoscaler/web: scales it (2 to 5 replicas)",
		"NetworkPolicy/deny-all: all Pods of the namespace",
		"PodDisruptionBudget/web: selector tier in (front)",
		"Service/web: selector app=web",
	}
	if !r.Supported || !r.TemplateLabels || !slices.Equal(got, want) {
		t.Errorf("deployment %+v:\n%s", r, strings.Join(got, "\n"))
	}
	r, got = lines("uid-pod")
	want = []string{
		"NetworkPolicy/deny-all: all Pods of the namespace",
		"PodDisruptionBudget/web: selector tier in (front)",
		"Service/hashed: selector pod-template-hash=abc",
		"Service/web: selector app=web",
	}
	if !r.Supported || r.TemplateLabels || !slices.Equal(got, want) {
		t.Errorf("pod %+v:\n%s", r, strings.Join(got, "\n"))
	}
	_, got = lines("uid-cron")
	if !slices.Equal(got, []string{"NetworkPolicy/deny-all: all Pods of the namespace"}) {
		t.Errorf("cronjob: %q", got)
	}
	if r, _ := lines("uid-svc"); r.Supported || len(r.Users) != 0 {
		t.Errorf("a Service: %+v", r)
	}
}

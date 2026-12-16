package web

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestReferences(t *testing.T) {
	spec, err := podSpec(json.RawMessage(`{
		"imagePullSecrets": [{"name": "pull"}],
		"volumes": [
			{"name": "cfg", "configMap": {"name": "app"}},
			{"name": "tls", "secret": {"secretName": "cert"}},
			{"name": "all", "projected": {"sources": [{"configMap": {"name": "extra"}}, {"secret": {"name": "token"}}]}},
			{"name": "data", "persistentVolumeClaim": {"claimName": "data"}},
			{"name": "vault", "csi": {"driver": "secrets-store", "nodePublishSecretRef": {"name": "creds"}}}
		],
		"initContainers": [{"name": "init", "envFrom": [{"configMapRef": {"name": "app"}}]}],
		"containers": [{"name": "main", "env": [
			{"name": "PASSWORD", "valueFrom": {"secretKeyRef": {"name": "db", "key": "pw"}}},
			{"name": "MODE", "valueFrom": {"configMapKeyRef": {"name": "app", "key": "mode"}}},
			{"name": "PLAIN", "value": "app"}
		]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		resource, name string
		want           []string
	}{
		{"configmaps", "app", []string{"volume cfg", "envFrom of container init", "env MODE of container main"}},
		{"configmaps", "extra", []string{"volume all"}},
		{"configmaps", "db", nil},
		{"secrets", "db", []string{"env PASSWORD of container main"}},
		{"secrets", "cert", []string{"volume tls"}},
		{"secrets", "token", []string{"volume all"}},
		{"secrets", "pull", []string{"imagePullSecrets"}},
		{"secrets", "creds", []string{"volume vault (csi)"}},
		{"persistentvolumeclaims", "data", []string{"volume data"}},
		{"serviceaccounts", "default", []string{"serviceAccountName"}},
		{"serviceaccounts", "app", nil},
	} {
		if got := references(spec, tc.resource, tc.name); !slices.Equal(got, tc.want) {
			t.Errorf("%s %s: got %q, want %q", tc.resource, tc.name, got, tc.want)
		}
	}
	cron, _ := cronJobSpec(json.RawMessage(`{"jobTemplate": {"spec": {"template": {"spec": {"serviceAccountName": "backup"}}}}}`))
	if got := references(cron, "serviceaccounts", "backup"); len(got) != 1 {
		t.Errorf("cronjob: %q", got)
	}
}

func TestClaimTemplates(t *testing.T) {
	spec := json.RawMessage(`{"volumeClaimTemplates": [{"metadata": {"name": "data"}}]}`)
	for claim, want := range map[string]bool{"data-web-0": true, "data-web-12": true, "data-web-": false, "data-web-x": false, "data-webby-0": false, "other-web-0": false} {
		if got := len(claimTemplates(spec, "web", claim)) == 1; got != want {
			t.Errorf("%s: got %v", claim, got)
		}
	}
}

package cmd

import (
	"bytes"
	"testing"

	"github.com/guettli/konmon/internal/checks"
)

func TestDrainCheckOutput(t *testing.T) {
	line := func(f *checks.Finding) string { return f.Name + ": " + f.Message }
	for _, tc := range []struct {
		name     string
		findings []*checks.Finding
		notes    []string
		want     string
	}{
		{
			name: "safe",
			want: "PodDisruptionBudgets: ok\nRoom for its Pods on the other Nodes: ok\n\n" +
				"Draining w1 is safe: no budget blocks it and its Pods fit elsewhere.\n",
		},
		{
			name:  "not everything checked",
			notes: []string{"1 finding hidden by ignore rules (--config, --ignore-finding-regex)"},
			want: "PodDisruptionBudgets: ok\nRoom for its Pods on the other Nodes: ok\n" +
				"Note: 1 finding hidden by ignore rules (--config, --ignore-finding-regex)\n\n" +
				"Draining w1 looks safe, but not everything could be checked.\n",
		},
		{
			name: "a check failed",
			findings: []*checks.Finding{
				{Check: checks.ErrorCheck, Key: "node-loss-capacity", Message: "check node-loss-capacity failed for w1: took longer than 1s"},
				{Check: checks.ErrorCheck, Key: "other", Message: "not ours"},
			},
			want: "PodDisruptionBudgets: ok\nRoom for its Pods on the other Nodes:\n" +
				"  could not check: check node-loss-capacity failed for w1: took longer than 1s\n\n" +
				"Whether draining w1 is safe is not known: a check failed.\n",
		},
		{
			name: "both",
			findings: []*checks.Finding{
				{Check: "node-loss-capacity", Name: "w1", Message: "losing this Node leaves 1 Pod unscheduled"},
				{Check: "pdb-blocks-drain", Name: "db", Message: "never allows an eviction"},
			},
			want: "PodDisruptionBudgets:\n  db: never allows an eviction\n" +
				"Room for its Pods on the other Nodes:\n  w1: losing this Node leaves 1 Pod unscheduled\n\n" +
				"Draining w1 is not safe: kubectl drain hangs on PodDisruptionBudgets, and Pods stay unscheduled.\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			assessDrain(tc.findings, line).print(&b, "w1", tc.notes)
			if b.String() != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", b.String(), tc.want)
			}
		})
	}
}

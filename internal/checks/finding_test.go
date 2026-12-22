package checks

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestFindingLine(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	f := Finding{
		Check: "conditions", Namespace: "team-a", Name: "w1", UID: "u1", Message: "Condition Stalled=True",
		GVR:   schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"},
		Since: now.Add(-time.Minute),
	}
	if got, want := f.Line(now), "  team-a widgets w1 Condition Stalled=True (1m0s) [conditions]"; got != want {
		t.Errorf("Line:\n got %q\nwant %q", got, want)
	}
	if got, want := f.WideLine(now), "  team-a widgets.example.com w1 Condition Stalled=True (1m0s) [conditions]"; got != want {
		t.Errorf("WideLine:\n got %q\nwant %q", got, want)
	}
	f.GVR = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	if got, want := f.WideLine(now), "  team-a pods w1 Condition Stalled=True (1m0s) [conditions]"; got != want {
		t.Errorf("WideLine of the core group:\n got %q\nwant %q", got, want)
	}
}

func TestLegacyMessage(t *testing.T) {
	cases := []struct {
		f    Finding
		want string
	}{
		{
			Finding{
				Check: "conditions", Condition: "Progressing", Message: `Condition Progressing=False ProgressDeadlineExceeded: ReplicaSet "rs" <timed out>`,
				Details: map[string]string{"status": "False", "reason": "ProgressDeadlineExceeded", "message": `ReplicaSet "rs" <timed out>`},
			},
			`Condition Progressing=False ProgressDeadlineExceeded "ReplicaSet \"rs\" <timed out>"`,
		},
		{
			Finding{
				Check: "conditions", Condition: "Available", Message: "Condition Available=False MinimumReplicasUnavailable: no (available 1/3)",
				Details: map[string]string{"status": "False", "reason": "MinimumReplicasUnavailable", "message": "no"},
			},
			`Condition Available=False MinimumReplicasUnavailable "no" available 1/3`,
		},
		{
			Finding{
				Check: "conditions", Condition: "Ready", Message: "Condition Ready=False",
				Details: map[string]string{"status": "False"},
			},
			`Condition Ready=False  ""`,
		},
		{Finding{Check: "orphaned", Message: "not managed"}, ""},
		{Finding{Check: "conditions", Message: "no condition"}, ""},
	}
	for _, c := range cases {
		if got := c.f.LegacyMessage(); got != c.want {
			t.Errorf("LegacyMessage of %q = %q, want %q", c.f.Message, got, c.want)
		}
	}
}

func TestJSONStringify(t *testing.T) {
	ls, ps := string(rune(0x2028)), string(rune(0x2029))
	bs := `\`
	cases := [][2]string{
		{"a" + ls + "b" + ps + "c", `"a` + ls + "b" + ps + `c"`}, // goja does not escape them
		{"a" + bs + "u2028", `"a` + bs + bs + `u2028"`},
		{"<&>\n\"", `"<&>\n\""`},
		{"", `""`},
	}
	for _, c := range cases {
		if got := jsonStringify(c[0]); got != c[1] {
			t.Errorf("jsonStringify(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

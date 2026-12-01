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

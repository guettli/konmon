package volumestats

import "testing"

func TestFreePercent(t *testing.T) {
	u := func(v uint64) *uint64 { return &v }
	for _, tc := range []struct {
		used, free, total *uint64
		want              float64
		known             bool
	}{
		{u(75), u(25), u(200), 25, true}, // like df: reserved blocks are not free
		{nil, u(50), u(200), 25, true},
		{u(120), nil, u(100), 0, true}, // over-full, no available reported
		{u(30), nil, u(100), 70, true},
		{nil, nil, u(100), 0, false},
	} {
		got := FreePercent(tc.used, tc.free, tc.total)
		if (got != nil) != tc.known || got != nil && *got != tc.want {
			t.Errorf("%v %v %v: got %v", tc.used, tc.free, tc.total, got)
		}
	}
	a, b := 10.0, 5.0
	if *Lowest(&a, &b) != 5 || *Lowest(nil, &a) != 10 || Lowest(nil, nil) != nil {
		t.Error("Lowest")
	}
}

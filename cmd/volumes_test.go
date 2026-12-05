package cmd

import (
	"bytes"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/guettli/konmon/internal/checks"
)

func u(n uint64) *uint64 { return &n }

func pvc(ns, name, volume string) corev1.PersistentVolumeClaim {
	return corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: volume},
	}
}

func TestBuildVolumeReport(t *testing.T) {
	gi := uint64(1 << 30)
	stats := map[checks.VolumeKey]checks.VolumeStats{
		{Namespace: "loki", PVC: "storage-0"}: {
			Node: "n1", CapacityBytes: u(50 * gi), UsedBytes: u(30 * gi), AvailableBytes: u(20 * gi),
			Inodes: u(100), InodesUsed: u(4), InodesFree: u(96),
		},
		{Namespace: "db", PVC: "data-0"}: {
			// 1 Gi reserved for root: free% is 1/(18+1), not 1/20.
			Node: "n2", CapacityBytes: u(20 * gi), UsedBytes: u(18 * gi), AvailableBytes: u(1 * gi),
		},
		{Namespace: "app", PVC: "cache"}: {
			// The node's disk: shown, not in the total.
			Node: "n1", CapacityBytes: u(100 * gi), UsedBytes: u(90 * gi), AvailableBytes: u(10 * gi),
		},
		{Namespace: "app", PVC: "unknown"}: {Node: "n1"},
	}
	pvcs := []corev1.PersistentVolumeClaim{
		pvc("loki", "storage-0", "pv-loki"), pvc("db", "data-0", "pv-db"), pvc("app", "cache", "pv-cache"),
		pvc("app", "unknown", ""), pvc("db", "data-1", ""), pvc("app", "idle", ""),
	}
	pvs := map[string]*corev1.PersistentVolume{
		"pv-cache": {
			ObjectMeta: metav1.ObjectMeta{Name: "pv-cache", Annotations: map[string]string{"pv.kubernetes.io/provisioned-by": "rancher.io/local-path"}},
			Spec:       corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/x"}}},
		},
		"pv-db": {ObjectMeta: metav1.ObjectMeta{Name: "pv-db"}},
	}
	r := buildVolumeReport(stats, pvcs, pvs, nil)

	order := make([]string, 0, len(r.Volumes))
	for _, v := range r.Volumes {
		order = append(order, v.Namespace+"/"+v.PVC)
	}
	if got, want := strings.Join(order, " "), "db/data-0 app/cache loki/storage-0 app/unknown"; got != want {
		t.Errorf("order = %s, want %s", got, want)
	}
	if !r.Volumes[1].NodeFilesystem || r.Volumes[0].NodeFilesystem {
		t.Errorf("node fs: %+v", r.Volumes[:2])
	}
	if got := *r.Volumes[0].FreePercent; got < 5.2 || got > 5.3 {
		t.Errorf("free%% of db/data-0 = %v, want 1/19", got)
	}
	if r.Volumes[2].InodesFreePercent == nil || *r.Volumes[2].InodesFreePercent != 96 {
		t.Errorf("inodes free%% = %v", r.Volumes[2].InodesFreePercent)
	}
	if r.Total.Volumes != 2 || r.Total.CapacityBytes != 70*gi || r.Total.UsedBytes != 48*gi || r.Total.AvailableBytes != 21*gi {
		t.Errorf("total = %+v", r.Total)
	}
	if got, want := strings.Join(r.WithoutNumbers, " "), "app/idle db/data-1"; got != want {
		t.Errorf("not mounted = %s, want %s", got, want)
	}

	r.Complete = true
	var out bytes.Buffer
	if err := printVolumeReport(&out, r); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		"db data-0 n2 20.0Gi 18.0Gi 1.0Gi 5% -",
		"cache (node fs)",
		"Total 2 volumes 70.0Gi 48.0Gi 21.0Gi 30%",
		"not in the total",
		"No numbers (not mounted): 2 PVCs: app/idle, db/data-1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestBuildVolumeReportNamespaces(t *testing.T) {
	stats := map[checks.VolumeKey]checks.VolumeStats{
		{Namespace: "a", PVC: "x"}: {UsedBytes: u(1), AvailableBytes: u(1)},
		{Namespace: "b", PVC: "y"}: {UsedBytes: u(1), AvailableBytes: u(1)},
	}
	r := buildVolumeReport(stats, []corev1.PersistentVolumeClaim{pvc("a", "x", ""), pvc("b", "z", "")}, nil, []string{"a*"})
	if len(r.Volumes) != 1 || r.Volumes[0].PVC != "x" || len(r.WithoutNumbers) != 0 {
		t.Errorf("report = %+v", r)
	}
	// PVCs not listed: nothing is said about the unmounted ones.
	if r := buildVolumeReport(stats, nil, nil, nil); r.WithoutNumbers != nil || r.Total.Volumes != 2 {
		t.Errorf("report = %+v", r)
	}
}

func TestPrintVolumeReportIncomplete(t *testing.T) {
	var out bytes.Buffer
	r := volumeReport{Volumes: []volumeRow{}, WithoutNumbers: []string{"a/x"}}
	if err := printVolumeReport(&out, r); err != nil {
		t.Fatal(err)
	}
	want := "No volumes with numbers.\nNo numbers (not mounted, or on a node which could not be asked): 1 PVC: a/x\n"
	if out.String() != want {
		t.Errorf("output = %q, want %q", out.String(), want)
	}
}

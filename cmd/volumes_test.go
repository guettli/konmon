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
	pvs := []corev1.PersistentVolume{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-cache", Annotations: map[string]string{"pv.kubernetes.io/provisioned-by": "rancher.io/local-path"}},
			Spec: corev1.PersistentVolumeSpec{
				PersistentVolumeSource: corev1.PersistentVolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/x"}},
				ClaimRef:               &corev1.ObjectReference{Namespace: "app", Name: "cache"},
			},
		},
		{ObjectMeta: metav1.ObjectMeta{Name: "pv-db"}, Spec: corev1.PersistentVolumeSpec{ClaimRef: &corev1.ObjectReference{Namespace: "db", Name: "data-0"}}},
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

func TestBuildVolumeReportNodeFilesystemWithoutPVCs(t *testing.T) {
	// The PVCs could not be listed: the PV is still found by its claimRef.
	stats := map[checks.VolumeKey]checks.VolumeStats{{Namespace: "a", PVC: "x"}: {UsedBytes: u(1), AvailableBytes: u(1)}}
	pvs := []corev1.PersistentVolume{{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"pv.kubernetes.io/provisioned-by": "openebs.io/local"}},
		Spec: corev1.PersistentVolumeSpec{
			PersistentVolumeSource: corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/x"}},
			ClaimRef:               &corev1.ObjectReference{Namespace: "a", Name: "x"},
		},
	}}
	r := buildVolumeReport(stats, nil, pvs, nil)
	if !r.Volumes[0].NodeFilesystem || r.Total.Volumes != 0 {
		t.Errorf("report = %+v", r)
	}
}

func TestNodeFilesystem(t *testing.T) {
	annotated := func(src corev1.PersistentVolumeSource) *corev1.PersistentVolume {
		return &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"pv.kubernetes.io/provisioned-by": "rancher.io/local-path"}},
			Spec:       corev1.PersistentVolumeSpec{PersistentVolumeSource: src},
		}
	}
	if nodeFilesystem(annotated(corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{}})) {
		t.Error("an annotated CSI volume is not on the node's filesystem")
	}
	if !nodeFilesystem(annotated(corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{}})) {
		t.Error("a local-path local volume is on the node's filesystem")
	}
	if nodeFilesystem(&corev1.PersistentVolume{Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{}}}}) {
		t.Error("a local PV on a disk of its own is checked")
	}
	if nodeFilesystem(nil) {
		t.Error("no PV")
	}
}

func TestBuildVolumeReportSortsByInodesAndSumsWithoutCapacity(t *testing.T) {
	stats := map[checks.VolumeKey]checks.VolumeStats{
		// 90% space free, but the inodes are almost gone: the fullest.
		{Namespace: "a", PVC: "inodes"}: {UsedBytes: u(10), AvailableBytes: u(90), InodesUsed: u(99), InodesFree: u(1)},
		// No capacity: used + available count as its size.
		{Namespace: "a", PVC: "space"}: {UsedBytes: u(50), AvailableBytes: u(50)},
	}
	r := buildVolumeReport(stats, nil, nil, nil)
	if r.Volumes[0].PVC != "inodes" {
		t.Errorf("order = %+v", r.Volumes)
	}
	if r.Total.CapacityBytes != 200 {
		t.Errorf("total capacity = %d, want 200", r.Total.CapacityBytes)
	}
}

func TestOptPercentRoundsDown(t *testing.T) {
	p := 0.4
	if got := optPercent(&p); got != "0%" {
		t.Errorf("optPercent(0.4) = %s", got)
	}
}

func TestVolumeReportKeepBelow(t *testing.T) {
	stats := map[checks.VolumeKey]checks.VolumeStats{
		{Namespace: "a", PVC: "full"}:    {UsedBytes: u(95), AvailableBytes: u(5)},
		{Namespace: "a", PVC: "inodes"}:  {UsedBytes: u(10), AvailableBytes: u(90), InodesUsed: u(90), InodesFree: u(10)},
		{Namespace: "a", PVC: "fine"}:    {UsedBytes: u(50), AvailableBytes: u(50)},
		{Namespace: "a", PVC: "unknown"}: {},
	}
	r := buildVolumeReport(stats, nil, nil, nil)
	r.keepBelow(20)
	if len(r.Volumes) != 2 || r.Volumes[0].PVC != "full" || r.Volumes[1].PVC != "inodes" || r.Hidden != 1 || r.Unknown != 1 || r.Total.Volumes != 3 {
		t.Fatalf("report = %+v", r)
	}
	var out bytes.Buffer
	if err := printVolumeReport(&out, r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "1 volume with at least 20% free not shown (--min-free).\n1 volume without percentages") {
		t.Errorf("output:\n%s", out.String())
	}

	r = buildVolumeReport(stats, nil, nil, nil)
	r.keepBelow(1.5)
	out.Reset()
	if err := printVolumeReport(&out, r); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "No volume has less than 1.5% free.\n") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestParsePercent(t *testing.T) {
	for in, want := range map[string]float64{"20": 20, "20%": 20, "7.5 %": 7.5, "0": 0, "100%": 100} {
		if got, err := parsePercent(in); err != nil || got != want {
			t.Errorf("parsePercent(%q) = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "x", "-1", "101", "NaN"} {
		if _, err := parsePercent(in); err == nil {
			t.Errorf("parsePercent(%q): no error", in)
		}
	}
}

func TestNodeDiskRows(t *testing.T) {
	rows := nodeDiskRows(map[string]checks.NodeDisk{
		"n1": {Node: "n1", Root: &checks.FsStats{UsedBytes: u(50), AvailableBytes: u(50), CapacityBytes: u(100)}},
		"n2": {
			Node:  "n2",
			Root:  &checks.FsStats{UsedBytes: u(10), AvailableBytes: u(90), CapacityBytes: u(100), InodesUsed: u(99), InodesFree: u(1)},
			Image: &checks.FsStats{UsedBytes: u(80), AvailableBytes: u(20), CapacityBytes: u(100)},
		},
	})
	got := make([]string, 0, len(rows))
	for _, r := range rows {
		got = append(got, r.Node+"/"+r.Disk)
	}
	if strings.Join(got, " ") != "n2/root n2/image n1/root" {
		t.Errorf("order = %v", got)
	}
	var out bytes.Buffer
	if err := printVolumeReport(&out, volumeReport{Volumes: []volumeRow{}, NodeDisks: rows}); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(strings.Fields(out.String()), " "); !strings.Contains(text, "Node disks: NODE DISK SIZE USED FREE FREE% INODES FREE% n2 root 100 10 90 90% 1%") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestKeepBelowNodeDisks(t *testing.T) {
	r := volumeReport{Volumes: []volumeRow{}, NodeDisks: nodeDiskRows(map[string]checks.NodeDisk{
		"full": {Node: "full", Root: &checks.FsStats{UsedBytes: u(95), AvailableBytes: u(5), CapacityBytes: u(100)}},
		"fine": {Node: "fine", Root: &checks.FsStats{UsedBytes: u(5), AvailableBytes: u(95), CapacityBytes: u(100)}},
	})}
	r.keepBelow(20)
	if len(r.NodeDisks) != 1 || r.NodeDisks[0].Node != "full" || r.HiddenNodeDisks != 1 {
		t.Errorf("report = %+v", r)
	}
}

package cmd

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/klog/v2"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/volumestats"
)

var volumesOpts struct {
	kube         kubeFlags
	namespaces   []string
	nodeSelector string
	output       string
}

var volumesCmd = &cobra.Command{
	Use:   "volumes",
	Short: "Show how full the volumes of PersistentVolumeClaims are, the fullest first",
	Long: `Show the size, used and free space and the free inodes of the volumes of
PersistentVolumeClaims, the fullest first: sorted by free space or free
inodes in percent, whichever is lower.
The numbers come from the kubelets (needs get on nodes/proxy), like those of
the check pvc-almost-full, so only mounted volumes have numbers; the others
are counted below the table.

A volume of a provisioner which makes a directory on the node's filesystem
(local-path, OpenEBS LocalPV hostpath) is marked "(node fs)": its numbers
are those of the node's disk, which all such volumes of the node share. It
is not added to the total.

Examples:
  konmon volumes
  konmon volumes -n my-app
  konmon volumes -o json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return volumes(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	},
}

func init() {
	f := volumesCmd.Flags()
	volumesOpts.kube.register(f)
	f.StringSliceVarP(&volumesOpts.namespaces, "namespace", "n", nil,
		"Only show volumes of PersistentVolumeClaims in these namespaces. Comma-separated, glob patterns allowed.")
	f.StringVar(&volumesOpts.nodeSelector, "volume-stats-node-selector", defaultVolumeStatsNodeSelector,
		"Label selector of the Nodes whose kubelets are asked.")
	f.StringVarP(&volumesOpts.output, "output", "o", "table", "Output format: table or json.")
	rootCmd.AddCommand(volumesCmd)
}

// volumeRow is one mounted volume.
type volumeRow struct {
	Namespace string `json:"namespace"`
	PVC       string `json:"pvc"`
	Node      string `json:"node"`
	Pod       string `json:"pod"`
	// NodeFilesystem: a directory on the node's filesystem; the numbers
	// are the node's disk.
	NodeFilesystem bool    `json:"nodeFilesystem,omitempty"`
	CapacityBytes  *uint64 `json:"capacityBytes,omitempty"`
	UsedBytes      *uint64 `json:"usedBytes,omitempty"`
	AvailableBytes *uint64 `json:"availableBytes,omitempty"`
	// FreePercent and InodesFreePercent are nil if not known.
	FreePercent       *float64 `json:"freePercent,omitempty"`
	InodesFreePercent *float64 `json:"inodesFreePercent,omitempty"`
	// sortKey is the lower of both percentages: full is full, of space or
	// of inodes.
	sortKey *float64
}

func lowest(a, b *float64) *float64 {
	if a == nil || b != nil && *b < *a {
		return b
	}
	return a
}

// volumeTotal sums the volumes which are not on a node's filesystem and
// whose numbers are known.
type volumeTotal struct {
	Volumes        int      `json:"volumes"`
	CapacityBytes  uint64   `json:"capacityBytes"`
	UsedBytes      uint64   `json:"usedBytes"`
	AvailableBytes uint64   `json:"availableBytes"`
	FreePercent    *float64 `json:"freePercent,omitempty"`
}

type volumeReport struct {
	Volumes []volumeRow `json:"volumes"`
	Total   volumeTotal `json:"total"`
	// WithoutNumbers: PVCs without numbers (namespace/name); nil if the
	// PVCs could not be listed. Not mounted, if Complete.
	WithoutNumbers []string `json:"withoutNumbers"`
	// Complete: every kubelet could be asked (listing PVCs or PVs may
	// still have failed: see Warnings).
	Complete bool `json:"complete"`
	// Warnings: what could not be read, so numbers may be missing.
	Warnings []string `json:"warnings,omitempty"`
}

// freePercent is the free part like df: available / (used + available),
// so blocks reserved for root do not count as free.
func freePercent(used, free, total *uint64) *float64 {
	var p float64
	switch {
	case used != nil && free != nil && *used+*free > 0:
		p = 100 * float64(*free) / float64(*used+*free)
	case free != nil && total != nil && *total > 0:
		p = 100 * float64(*free) / float64(*total)
	default:
		return nil
	}
	return &p
}

// nodeFilesystem: the PV is a directory on the node's filesystem, made by
// a provisioner like local-path (the same rule as pvc-almost-full).
func nodeFilesystem(pv *corev1.PersistentVolume) bool {
	if pv == nil || (pv.Spec.Local == nil && pv.Spec.HostPath == nil) {
		return false
	}
	switch pv.Annotations["pv.kubernetes.io/provisioned-by"] {
	case "rancher.io/local-path", "openebs.io/local":
		return true
	}
	return false
}

// buildVolumeReport makes the report from the kubelet stats. pvcs are the
// listed PVCs (nil if they could not be listed), pvs the listed PVs: they
// are found by their claimRef, which works without the PVCs. namespaces
// (glob patterns) filters; empty shows all.
func buildVolumeReport(stats map[checks.VolumeKey]checks.VolumeStats, pvcs []corev1.PersistentVolumeClaim,
	pvs []corev1.PersistentVolume, namespaces []string,
) volumeReport {
	show := func(ns string) bool { return len(namespaces) == 0 || matchGlob(ns, namespaces) }
	pvOf := map[checks.VolumeKey]*corev1.PersistentVolume{}
	for i := range pvs {
		if ref := pvs[i].Spec.ClaimRef; ref != nil {
			pvOf[checks.VolumeKey{Namespace: ref.Namespace, PVC: ref.Name}] = &pvs[i]
		}
	}
	r := volumeReport{Volumes: []volumeRow{}}
	for k, st := range stats {
		if !show(k.Namespace) {
			continue
		}
		row := volumeRow{
			Namespace: k.Namespace, PVC: k.PVC, Node: st.Node, Pod: st.Pod,
			NodeFilesystem: nodeFilesystem(pvOf[k]),
			CapacityBytes:  st.CapacityBytes, UsedBytes: st.UsedBytes, AvailableBytes: st.AvailableBytes,
			FreePercent:       freePercent(st.UsedBytes, st.AvailableBytes, st.CapacityBytes),
			InodesFreePercent: freePercent(st.InodesUsed, st.InodesFree, st.Inodes),
		}
		row.sortKey = lowest(row.FreePercent, row.InodesFreePercent)
		r.Volumes = append(r.Volumes, row)
		if row.NodeFilesystem || st.UsedBytes == nil || st.AvailableBytes == nil {
			continue
		}
		r.Total.Volumes++
		r.Total.UsedBytes += *st.UsedBytes
		r.Total.AvailableBytes += *st.AvailableBytes
		if st.CapacityBytes != nil {
			r.Total.CapacityBytes += *st.CapacityBytes
		} else {
			r.Total.CapacityBytes += *st.UsedBytes + *st.AvailableBytes
		}
	}
	if r.Total.Volumes > 0 {
		r.Total.FreePercent = freePercent(&r.Total.UsedBytes, &r.Total.AvailableBytes, nil)
	}
	// The fullest first, of space or inodes; unknown percentages last.
	slices.SortFunc(r.Volumes, func(a, b volumeRow) int {
		switch {
		case a.sortKey == nil && b.sortKey != nil:
			return 1
		case a.sortKey != nil && b.sortKey == nil:
			return -1
		case a.sortKey != nil && b.sortKey != nil && *a.sortKey != *b.sortKey:
			return cmp.Compare(*a.sortKey, *b.sortKey)
		}
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.PVC, b.PVC))
	})
	if pvcs != nil {
		r.WithoutNumbers = []string{}
		for i := range pvcs {
			k := checks.VolumeKey{Namespace: pvcs[i].Namespace, PVC: pvcs[i].Name}
			if _, ok := stats[k]; !ok && show(k.Namespace) {
				r.WithoutNumbers = append(r.WithoutNumbers, k.Namespace+"/"+k.PVC)
			}
		}
		slices.Sort(r.WithoutNumbers)
	}
	return r
}

// binary formats bytes like a Kubernetes quantity: 1.5Gi.
func binaryBytes(n uint64) string {
	units := []string{"", "Ki", "Mi", "Gi", "Ti", "Pi", "Ei"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatUint(n, 10)
	}
	return fmt.Sprintf("%.1f%s", f, units[i])
}

func optBinary(n *uint64) string {
	if n == nil {
		return "-"
	}
	return binaryBytes(*n)
}

func optPercent(p *float64) string {
	if p == nil {
		return "-"
	}
	// Rounded down, like the "% full" of pvc-almost-full rounded up:
	// 0.4% free is 0%, not almost-full-and-fine.
	return fmt.Sprintf("%.0f%%", math.Floor(*p))
}

func printVolumeReport(w io.Writer, r volumeReport) error {
	if len(r.Volumes) == 0 {
		fmt.Fprintln(w, "No volumes with numbers.")
	} else if err := printVolumeTable(w, r); err != nil {
		return err
	}
	if n := len(r.WithoutNumbers); n > 0 {
		names := r.WithoutNumbers
		more := ""
		if n > 10 {
			names, more = names[:10], fmt.Sprintf(" and %d more (-o json lists all)", n-10)
		}
		why := "not mounted"
		if !r.Complete {
			why = "not mounted, or on a node which could not be asked"
		}
		fmt.Fprintf(w, "No numbers (%s): %s: %s%s\n", why, plural(n, "PVC"), strings.Join(names, ", "), more)
	}
	return nil
}

func printVolumeTable(w io.Writer, r volumeReport) error {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "NAMESPACE\tPVC\tNODE\tSIZE\tUSED\tFREE\tFREE%\tINODES FREE%")
	nodeFS := false
	for _, v := range r.Volumes {
		name := v.PVC
		if v.NodeFilesystem {
			name += " (node fs)"
			nodeFS = true
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", v.Namespace, name, v.Node,
			optBinary(v.CapacityBytes), optBinary(v.UsedBytes), optBinary(v.AvailableBytes),
			optPercent(v.FreePercent), optPercent(v.InodesFreePercent))
	}
	fmt.Fprintf(t, "Total\t%s\t\t%s\t%s\t%s\t%s\t\n", plural(r.Total.Volumes, "volume"),
		binaryBytes(r.Total.CapacityBytes), binaryBytes(r.Total.UsedBytes), binaryBytes(r.Total.AvailableBytes), optPercent(r.Total.FreePercent))
	if err := t.Flush(); err != nil {
		return err
	}
	if nodeFS {
		fmt.Fprintln(w, "(node fs): a directory on the node's filesystem; the numbers are the node's disk, not in the total.")
	}
	return nil
}

func volumes(ctx context.Context, out, errOut io.Writer) error {
	o := &volumesOpts
	if o.output != "table" && o.output != "json" {
		return fmt.Errorf("--output: want table or json, got %q", o.output)
	}
	if _, err := globMatcher(o.namespaces); err != nil {
		return fmt.Errorf("--namespace: %w", err)
	}
	log, err := newLogger()
	if err != nil {
		return err
	}
	klog.SetSlogLogger(log)
	config, _, _, err := o.kube.clients()
	if err != nil {
		return err
	}
	core, err := corev1client.NewForConfig(config)
	if err != nil {
		return err
	}
	var warnings []string

	c := &volumestats.Collector{Client: core.RESTClient(), MaxAge: time.Hour}
	nodes, err := volumeStatsNodes(ctx, core, o.nodeSelector)
	if err != nil {
		return fmt.Errorf("listing Nodes (needs list on nodes): %w", err)
	}
	failed := c.Update(ctx, nodes, time.Now())
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(nodes) > 0 && len(failed) == len(nodes) {
		n := slices.Min(slices.Collect(maps.Keys(failed)))
		return fmt.Errorf("cannot read volume stats from the kubelets (needs get on nodes/proxy), %s failed: %w", plural(len(nodes), "node"), failed[n])
	}
	for _, n := range slices.Sorted(maps.Keys(failed)) {
		// The error names the node.
		warnings = append(warnings, fmt.Sprintf("cannot read volume stats (needs get on nodes/proxy), the volumes of node %s are missing: %v", n, failed[n]))
	}
	stats, _ := c.Stats(time.Now())

	// The PVCs: for the volume names and the ones which are not mounted.
	// With plain namespaces only those: RBAC may allow no more.
	var pvcs []corev1.PersistentVolumeClaim
	listNS := plainNamespaces(o.namespaces)
	if len(listNS) == 0 {
		listNS = []string{""}
	}
	for _, ns := range listNS {
		list, err := core.PersistentVolumeClaims(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot list PersistentVolumeClaims, the ones not mounted are not shown: %v", err))
			pvcs = nil
			break
		}
		if pvcs == nil {
			pvcs = []corev1.PersistentVolumeClaim{}
		}
		pvcs = append(pvcs, list.Items...)
	}
	var pvs []corev1.PersistentVolume
	if list, err := core.PersistentVolumes().List(ctx, metav1.ListOptions{}); err != nil {
		warnings = append(warnings, fmt.Sprintf("cannot list PersistentVolumes, volumes on a node's filesystem are not marked and count in the total: %v", err))
	} else {
		pvs = list.Items
	}

	r := buildVolumeReport(stats, pvcs, pvs, o.namespaces)
	r.Warnings = warnings
	r.Complete = len(failed) == 0
	if o.output == "json" {
		return writeJSON(out, r)
	}
	for _, w := range warnings {
		fmt.Fprintln(errOut, "Warning:", w)
	}
	return printVolumeReport(out, r)
}

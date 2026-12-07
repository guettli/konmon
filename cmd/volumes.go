package cmd

import (
	"cmp"
	"context"
	"errors"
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
	minFree      string
	sort         string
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

With --db the numbers come from the database of konmon run instead of the
kubelets (no access to nodes/proxy needed), with the growth of every volume
(a line through the hourly samples of the last 3 days) and the day it is
full at that growth; --sort full puts the soonest full first.

With --min-free only the volumes with less free space or inodes are shown,
for scripts and CI. Exit code 1: there is one; 2: there is none, but some
kubelet could not be asked; 3: konmon could not check (as for any error).

Examples:
  konmon volumes
  konmon volumes -n my-app
  konmon volumes --min-free 20%   # exit code 1 if a volume has less than 20% free
  konmon volumes --db konmon.db --sort full   # the growth, from konmon run
  konmon volumes -o json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return volumes(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), cmd.Flags().Changed("min-free"), cmd.Flags().Changed("db"))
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
	f.StringVar(&volumesOpts.sort, "sort", "free", "Order: free (the fullest first) or full (the soonest full first, by the growth; needs --db).")
	f.StringVar(&volumesOpts.minFree, "min-free", "",
		"Only show volumes and node disks with less free space or inodes than this percentage (e.g. 20%), and exit with 1 if there is one. The total still covers all volumes.")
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
	// GrowthBytesPerDay, GrowthSince and FullAt: the trend (--db); nil if
	// not known; FullAt also if the growth is not steady.
	GrowthBytesPerDay *float64   `json:"growthBytesPerDay,omitempty"`
	GrowthSince       *time.Time `json:"growthSince,omitempty"`
	FullAt            *time.Time `json:"fullAt,omitempty"`
	// sortKey is the lower of both percentages: full is full, of space or
	// of inodes.
	sortKey *float64
}

// parsePercent parses "20" or "20%".
func parsePercent(s string) (float64, error) {
	p, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%")), 64)
	if err != nil || math.IsNaN(p) || p < 0 || p > 100 {
		return 0, fmt.Errorf("want a percentage from 0 to 100, got %q", s)
	}
	return p, nil
}

// keepBelow keeps only the volumes and node disks with less than minFree
// percent free space or inodes; the total stays that of all volumes.
// Volumes without numbers are hidden too.
func (r *volumeReport) keepBelow(minFree float64) {
	kept := r.Volumes[:0]
	for _, v := range r.Volumes {
		switch {
		case v.sortKey == nil:
			r.Unknown++
		case *v.sortKey < minFree:
			kept = append(kept, v)
		default:
			r.Hidden++
		}
	}
	r.Volumes = kept
	r.MinFree = &minFree
	disks := r.NodeDisks[:0]
	for _, d := range r.NodeDisks {
		if d.sortKey != nil && *d.sortKey < minFree {
			disks = append(disks, d)
		} else {
			r.HiddenNodeDisks++
		}
	}
	r.NodeDisks = disks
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
	// Source of the numbers: "kubelets" or "database" (--db).
	Source string `json:"source"`
	// Complete: every kubelet could be asked, or with --db: the samples
	// are current and the cluster could be asked (listing PVCs or PVs may
	// still have failed: see Warnings).
	Complete bool `json:"complete"`
	// Hidden: volumes with at least MinFree percent free, not listed.
	Hidden int `json:"hidden,omitempty"`
	// Unknown: volumes without percentages, not listed with MinFree.
	Unknown int      `json:"unknown,omitempty"`
	MinFree *float64 `json:"minFree,omitempty"`
	// NodeDisks: the disks of the Nodes, the fullest first; not with -n.
	NodeDisks []nodeDiskRow `json:"nodeDisks,omitempty"`
	// HiddenNodeDisks: node disks with at least MinFree percent free.
	HiddenNodeDisks int `json:"hiddenNodeDisks,omitempty"`
	// Warnings: what could not be read, so numbers may be missing.
	Warnings []string `json:"warnings,omitempty"`
}

// nodeDiskRow is one disk of a Node: root (the kubelet's filesystem, where
// local-path volumes live) or image (container images, if separate).
type nodeDiskRow struct {
	Node              string   `json:"node"`
	Disk              string   `json:"disk"`
	CapacityBytes     *uint64  `json:"capacityBytes,omitempty"`
	UsedBytes         *uint64  `json:"usedBytes,omitempty"`
	AvailableBytes    *uint64  `json:"availableBytes,omitempty"`
	FreePercent       *float64 `json:"freePercent,omitempty"`
	InodesFreePercent *float64 `json:"inodesFreePercent,omitempty"`
	sortKey           *float64
}

// nodeDiskRows lists the disks of the Nodes, the fullest first.
func nodeDiskRows(disks map[string]checks.NodeDisk) []nodeDiskRow {
	var rows []nodeDiskRow
	for _, d := range disks {
		if d.Root == nil {
			continue
		}
		for _, fs := range []struct {
			name  string
			stats *checks.FsStats
		}{{"root", d.Root}, {"image", d.Image}} {
			if fs.stats == nil {
				continue
			}
			row := nodeDiskRow{
				Node: d.Node, Disk: fs.name,
				CapacityBytes: fs.stats.CapacityBytes, UsedBytes: fs.stats.UsedBytes, AvailableBytes: fs.stats.AvailableBytes,
				FreePercent:       freePercent(fs.stats.UsedBytes, fs.stats.AvailableBytes, fs.stats.CapacityBytes),
				InodesFreePercent: freePercent(fs.stats.InodesUsed, fs.stats.InodesFree, fs.stats.Inodes),
			}
			row.sortKey = lowest(row.FreePercent, row.InodesFreePercent)
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b nodeDiskRow) int {
		switch {
		case a.sortKey == nil && b.sortKey != nil:
			return 1
		case a.sortKey != nil && b.sortKey == nil:
			return -1
		case a.sortKey != nil && b.sortKey != nil && *a.sortKey != *b.sortKey:
			return cmp.Compare(*a.sortKey, *b.sortKey)
		}
		return cmp.Or(cmp.Compare(a.Node, b.Node), cmp.Compare(a.Disk, b.Disk))
	})
	return rows
}

func printNodeDisks(w io.Writer, rows []nodeDiskRow) error {
	fmt.Fprintln(w, "\nNode disks:")
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "NODE\tDISK\tSIZE\tUSED\tFREE\tFREE%\tINODES FREE%")
	for _, r := range rows {
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Node, r.Disk, optBinary(r.CapacityBytes), optBinary(r.UsedBytes),
			optBinary(r.AvailableBytes), optPercent(r.FreePercent), optPercent(r.InodesFreePercent))
	}
	return t.Flush()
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
		if t := st.Trend; t != nil {
			g, since := t.BytesPerDay, t.Since
			row.GrowthBytesPerDay, row.GrowthSince = &g, &since
			if !t.FullAt.IsZero() {
				f := t.FullAt
				row.FullAt = &f
			}
		}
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

// exactPercent formats a threshold as given: 7.5%.
func exactPercent(p float64) string {
	return strconv.FormatFloat(p, 'f', -1, 64) + "%"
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
	switch {
	case len(r.Volumes) > 0:
		if err := printVolumeTable(w, r); err != nil {
			return err
		}
	case r.MinFree != nil:
		fmt.Fprintf(w, "No volume has less than %s free.\n", exactPercent(*r.MinFree))
	default:
		fmt.Fprintln(w, "No volumes with numbers.")
	}
	if r.Hidden > 0 {
		fmt.Fprintf(w, "%s with at least %s free not shown (--min-free).\n", plural(r.Hidden, "volume"), exactPercent(*r.MinFree))
	}
	if r.Unknown > 0 {
		fmt.Fprintf(w, "%s without percentages (the kubelet reports no numbers) not shown.\n", plural(r.Unknown, "volume"))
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
	if len(r.NodeDisks) > 0 {
		return printNodeDisks(w, r.NodeDisks)
	}
	return nil
}

// growth formats the growth per day: "+1.2Gi", "-300Mi", "0".
func growth(g *float64) string {
	switch {
	case g == nil:
		return "-"
	case *g >= 1:
		return "+" + binaryBytes(uint64(*g))
	case *g <= -1:
		return "-" + binaryBytes(uint64(-*g))
	}
	return "0"
}

// fullAt formats when a volume is full at its growth: the day; "-" if it
// does not grow.
func fullAt(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format(time.DateOnly)
}

// sortBySoonestFull puts the volumes which are full soonest first; those
// which do not grow keep their order (the fullest first) after them.
func sortBySoonestFull(rows []volumeRow) {
	slices.SortStableFunc(rows, func(a, b volumeRow) int {
		switch {
		case a.FullAt == nil && b.FullAt == nil:
			return 0
		case a.FullAt == nil:
			return 1
		case b.FullAt == nil:
			return -1
		}
		return a.FullAt.Compare(*b.FullAt)
	})
}

func printVolumeTable(w io.Writer, r volumeReport) error {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	trends := slices.ContainsFunc(r.Volumes, func(v volumeRow) bool { return v.GrowthBytesPerDay != nil })
	header := "NAMESPACE\tPVC\tNODE\tSIZE\tUSED\tFREE\tFREE%\tINODES FREE%"
	if trends {
		header += "\tGROWTH/DAY\tFULL"
	}
	fmt.Fprintln(t, header)
	nodeFS := false
	for _, v := range r.Volumes {
		name := v.PVC
		if v.NodeFilesystem {
			name += " (node fs)"
			nodeFS = true
		}
		line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s", v.Namespace, name, v.Node,
			optBinary(v.CapacityBytes), optBinary(v.UsedBytes), optBinary(v.AvailableBytes),
			optPercent(v.FreePercent), optPercent(v.InodesFreePercent))
		if trends {
			line += "\t" + growth(v.GrowthBytesPerDay) + "\t" + fullAt(v.FullAt)
		}
		fmt.Fprintln(t, line)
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

// volumes runs the command; gate: --min-free was given (also empty, which
// is an error, not "no filter").
func volumes(ctx context.Context, out, errOut io.Writer, gate, fromDB bool) error {
	o := &volumesOpts
	if o.output != "table" && o.output != "json" {
		return fmt.Errorf("--output: want table or json, got %q", o.output)
	}
	minFree := -1.0
	if gate {
		p, err := parsePercent(o.minFree)
		if err != nil {
			return fmt.Errorf("--min-free: %w", err)
		}
		minFree = p
	}
	if _, err := globMatcher(o.namespaces); err != nil {
		return fmt.Errorf("--namespace: %w", err)
	}
	log, err := newLogger()
	if err != nil {
		return err
	}
	klog.SetSlogLogger(log)
	if o.sort != "free" && o.sort != "full" {
		return fmt.Errorf("--sort: want free or full, got %q", o.sort)
	}
	if o.sort == "full" && !fromDB {
		return errors.New("--sort full needs --db: the growth of volumes comes from the database of konmon run")
	}
	var warnings []string
	var (
		stats    map[checks.VolumeKey]checks.VolumeStats
		disks    map[string]checks.NodeDisk
		complete bool
		core     corev1client.CoreV1Interface
	)
	config, _, _, kubeErr := o.kube.clients()
	if kubeErr == nil {
		core, kubeErr = corev1client.NewForConfig(config)
	}
	if fromDB {
		// The numbers come from the database: no kubelet is asked. The
		// cluster is still asked for the PVCs and PVs, if it can be.
		now := time.Now()
		var newest time.Time
		stats, newest, err = volumeStatsFromDB(ctx, dbPath, now)
		if err != nil {
			return err
		}
		complete = now.Sub(newest) <= dbMaxAge && kubeErr == nil
		if now.Sub(newest) > dbMaxAge {
			warnings = append(warnings, fmt.Sprintf("the newest volume usage in the database is from %s: is konmon run running?", newest.UTC().Format(time.RFC3339)))
		}
		if kubeErr != nil {
			warnings = append(warnings, fmt.Sprintf("cannot ask the cluster, the PVCs which are not mounted and volumes on a node's filesystem are not known: %v", kubeErr))
		}
	} else {
		if kubeErr != nil {
			return kubeErr
		}
		stats, disks, complete, err = volumeStatsLive(ctx, core, o.nodeSelector, &warnings)
		if err != nil {
			return err
		}
	}
	// The PVCs: for the volume names and the ones which are not mounted.
	// With plain namespaces only those: RBAC may allow no more.
	var pvcs []corev1.PersistentVolumeClaim
	listNS := plainNamespaces(o.namespaces)
	if len(listNS) == 0 {
		listNS = []string{""}
	}
	if core == nil {
		listNS = nil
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
	if core != nil {
		if list, err := core.PersistentVolumes().List(ctx, metav1.ListOptions{}); err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot list PersistentVolumes, volumes on a node's filesystem are not marked and count in the total: %v", err))
		} else {
			pvs = list.Items
		}
	}

	r := buildVolumeReport(stats, pvcs, pvs, o.namespaces)
	if len(o.namespaces) == 0 {
		r.NodeDisks = nodeDiskRows(disks)
	}
	if o.sort == "full" {
		sortBySoonestFull(r.Volumes)
	}
	r.Warnings = warnings
	r.Complete = complete
	r.Source = "kubelets"
	if fromDB {
		r.Source = "database"
	}
	if minFree >= 0 {
		r.keepBelow(minFree)
	}
	if o.output == "json" {
		if err := writeJSON(out, r); err != nil {
			return err
		}
	} else {
		for _, w := range warnings {
			fmt.Fprintln(errOut, "Warning:", w)
		}
		if err := printVolumeReport(out, r); err != nil {
			return err
		}
	}
	switch {
	case minFree < 0:
		return nil
	case len(r.Volumes) > 0, len(r.NodeDisks) > 0:
		return errFindings
	case !r.Complete, r.Unknown > 0:
		// Not everything could be checked.
		return errIncomplete
	}
	return nil
}

// volumeStatsLive asks the kubelets of the Nodes which match selector.
// complete: every kubelet answered. It fails if none could be asked.
func volumeStatsLive(ctx context.Context, core corev1client.CoreV1Interface, selector string, warnings *[]string) (
	stats map[checks.VolumeKey]checks.VolumeStats, disks map[string]checks.NodeDisk, complete bool, err error,
) {
	c := &volumestats.Collector{Client: core.RESTClient(), MaxAge: time.Hour}
	nodes, err := volumeStatsNodes(ctx, core, selector)
	if err != nil {
		return nil, nil, false, fmt.Errorf("listing Nodes (needs list on nodes): %w", err)
	}
	failed := c.Update(ctx, nodes, time.Now())
	if err := ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	if len(nodes) == 0 {
		*warnings = append(*warnings, fmt.Sprintf("no Node matches --volume-stats-node-selector %q", selector))
	}
	if len(nodes) > 0 && len(failed) == len(nodes) {
		n := slices.Min(slices.Collect(maps.Keys(failed)))
		return nil, nil, false, fmt.Errorf("cannot read volume stats from the kubelets, %s failed: %w", plural(len(nodes), "node"), failed[n])
	}
	for _, n := range slices.Sorted(maps.Keys(failed)) {
		// The error names the node.
		*warnings = append(*warnings, fmt.Sprintf("cannot read volume stats, the volumes of node %s are missing: %v", n, failed[n]))
	}
	stats, _ = c.Stats(time.Now())
	disks, _ = c.NodeDisks(time.Now())
	return stats, disks, len(failed) == 0 && len(nodes) > 0, nil
}

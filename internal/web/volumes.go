package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
	"github.com/guettli/konmon/internal/volumestats"
)

// Volume is a PersistentVolumeClaim with the usage of its volume.
type Volume struct {
	Namespace    string `json:"namespace"`
	PVC          string `json:"pvc"`
	UID          string `json:"uid,omitempty"`
	StorageClass string `json:"storageClass,omitempty"`
	// Requested: spec.resources.requests.storage of the PVC.
	Requested string `json:"requested,omitempty"`
	// Mounted: the kubelet reported numbers (the newest sample is current).
	Mounted bool   `json:"mounted"`
	Node    string `json:"node,omitempty"`
	Pod     string `json:"pod,omitempty"`
	// NodeFilesystem: a directory on the node's filesystem (local-path):
	// the numbers are the node's disk.
	NodeFilesystem    bool       `json:"nodeFilesystem,omitempty"`
	CapacityBytes     *uint64    `json:"capacityBytes,omitempty"`
	UsedBytes         *uint64    `json:"usedBytes,omitempty"`
	AvailableBytes    *uint64    `json:"availableBytes,omitempty"`
	FreePercent       *float64   `json:"freePercent,omitempty"`
	InodesFreePercent *float64   `json:"inodesFreePercent,omitempty"`
	GrowthBytesPerDay *float64   `json:"growthBytesPerDay,omitempty"`
	GrowthSince       *time.Time `json:"growthSince,omitempty"`
	FullAt            *time.Time `json:"fullAt,omitempty"`
	SampledAt         time.Time  `json:"sampledAt,omitzero"`
}

var (
	pvcResource = schema.GroupResource{Resource: "persistentvolumeclaims"}
	pvResource  = schema.GroupResource{Resource: "persistentvolumes"}
)

// volumes serves the PVCs with the newest usage of their volumes and
// their growth, from the volume_usage table.
func (s *Server) volumes(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	result, newest, note, err := s.volumeList(r.Context(), now)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, map[string]any{"now": now, "newest": newest, "note": note, "volumes": result})
}

// volumeList returns the PVCs with the newest usage of their volumes, the
// fullest first, the time of the newest sample, and a note if the samples
// are missing or old.
func (s *Server) volumeList(ctx context.Context, now time.Time) (result []Volume, newest time.Time, note string, err error) {
	stats, newest, err := volumestats.StatsFromDB(ctx, s.Store, now)
	switch {
	case errors.Is(err, volumestats.ErrNoVolumeUsage):
		note, err = err.Error(), nil
	case err != nil && !newest.IsZero():
		note, err = err.Error(), nil // too old: konmon run is not running
	}
	if err != nil {
		return nil, newest, "", err
	}
	// The PV of a PVC by its volumeName; by its claimRef for PVCs which
	// are not stored (bound ones first: a Released PV may still point to
	// a deleted PVC of the same name).
	pvByName := map[string]*corev1.PersistentVolume{}
	pvOf := map[checks.VolumeKey]*corev1.PersistentVolume{}
	err = s.Store.LiveObjectsOf(ctx, pvResource, func(row store.ObjectRow, data []byte) error {
		var pv corev1.PersistentVolume
		if err := json.Unmarshal(data, &pv); err != nil {
			return nil //nolint:nilerr // not decodable: no PV, the volume is listed anyway
		}
		pvByName[row.Name] = &pv
		if ref := pv.Spec.ClaimRef; ref != nil {
			k := checks.VolumeKey{Namespace: ref.Namespace, PVC: ref.Name}
			if old, ok := pvOf[k]; !ok || old.Status.Phase != corev1.VolumeBound {
				pvOf[k] = &pv
			}
		}
		return nil
	})
	if err != nil {
		return nil, newest, "", err
	}
	result = []Volume{}
	seen := map[checks.VolumeKey]bool{}
	add := func(k checks.VolumeKey, v Volume, pv *corev1.PersistentVolume) {
		seen[k] = true
		if pv == nil {
			pv = pvOf[k]
		}
		v.NodeFilesystem = volumestats.NodeFilesystem(pv)
		if st, ok := stats[k]; ok {
			v.Mounted, v.Node, v.Pod, v.SampledAt = true, st.Node, st.Pod, st.Time
			v.CapacityBytes, v.UsedBytes, v.AvailableBytes = st.CapacityBytes, st.UsedBytes, st.AvailableBytes
			v.FreePercent = volumestats.FreePercent(st.UsedBytes, st.AvailableBytes, st.CapacityBytes)
			v.InodesFreePercent = volumestats.FreePercent(st.InodesUsed, st.InodesFree, st.Inodes)
			if t := st.Trend; t != nil {
				g, since := t.BytesPerDay, t.Since
				v.GrowthBytesPerDay, v.GrowthSince = &g, &since
				if !t.FullAt.IsZero() {
					f := t.FullAt
					v.FullAt = &f
				}
			}
		}
		result = append(result, v)
	}
	err = s.Store.LiveObjectsOf(ctx, pvcResource, func(row store.ObjectRow, data []byte) error {
		v := Volume{Namespace: row.Namespace, PVC: row.Name, UID: row.UID}
		var pvc corev1.PersistentVolumeClaim
		// Not decodable: listed without class and size.
		_ = json.Unmarshal(data, &pvc)
		if pvc.Spec.StorageClassName != nil {
			v.StorageClass = *pvc.Spec.StorageClassName
		}
		if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			v.Requested = q.String()
		}
		add(checks.VolumeKey{Namespace: row.Namespace, PVC: row.Name}, v, pvByName[pvc.Spec.VolumeName])
		return nil
	})
	if err != nil {
		return nil, newest, "", err
	}
	// Stats of PVCs which are not stored (excluded types or namespaces).
	for k := range stats {
		if !seen[k] {
			add(k, Volume{Namespace: k.Namespace, PVC: k.PVC}, nil)
		}
	}
	// The fullest first, of space or inodes; unknown last.
	low := func(v Volume) *float64 { return volumestats.Lowest(v.FreePercent, v.InodesFreePercent) }
	slices.SortFunc(result, func(a, b Volume) int {
		la, lb := low(a), low(b)
		switch {
		case la == nil && lb != nil:
			return 1
		case la != nil && lb == nil:
			return -1
		case la != nil && lb != nil && *la != *lb:
			return cmp.Compare(*la, *lb)
		}
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.PVC, b.PVC))
	})
	return result, newest, note, nil
}

// VolumePoint is an hourly sample of a volume.
type VolumePoint struct {
	At             time.Time `json:"at"`
	UID            string    `json:"uid,omitempty"`
	UsedBytes      *uint64   `json:"usedBytes,omitempty"`
	CapacityBytes  *uint64   `json:"capacityBytes,omitempty"`
	AvailableBytes *uint64   `json:"availableBytes,omitempty"`
	// Inodes, InodesUsed: when the kubelet reports them; a volume can run
	// out of inodes with space left.
	Inodes     *uint64 `json:"inodes,omitempty"`
	InodesUsed *uint64 `json:"inodesUsed,omitempty"`
}

// volumeSeries serves the hourly samples of the volume of a PVC of the
// last 3 days (the window of its growth): ?namespace=, ?pvc=.
func (s *Server) volumeSeries(w http.ResponseWriter, r *http.Request) {
	ns, pvc := r.URL.Query().Get("namespace"), r.URL.Query().Get("pvc")
	if ns == "" || pvc == "" {
		http.Error(w, "namespace and pvc are needed", http.StatusBadRequest)
		return
	}
	samples, err := s.Store.VolumeUsageOf(r.Context(), ns, pvc, s.now().Add(-volumestats.TrendWindow))
	if err != nil {
		s.fail(w, err)
		return
	}
	points := []VolumePoint{}
	for _, v := range samples {
		points = append(points, VolumePoint{
			At: v.At, UID: v.UID, UsedBytes: v.Stats.UsedBytes, CapacityBytes: v.Stats.CapacityBytes, AvailableBytes: v.Stats.AvailableBytes,
			Inodes: v.Stats.Inodes, InodesUsed: v.Stats.InodesUsed,
		})
	}
	slices.SortFunc(points, func(a, b VolumePoint) int { return a.At.Compare(b.At) })
	s.writeJSON(w, points)
}

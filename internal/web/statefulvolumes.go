package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/guettli/konmon/internal/store"
)

// StatefulVolume is a PVC of a StatefulSet with the usage of its volume.
type StatefulVolume struct {
	Volume
	Template string `json:"template"`
	Ordinal  int    `json:"ordinal"`
	// NoPod: the Pod of its ordinal is not stored (left after a
	// scale-down, the StatefulSet deleted, or not created yet).
	NoPod bool `json:"noPod,omitempty"`
}

type statefulVolumes struct {
	Note    string           `json:"note,omitempty"`
	Volumes []StatefulVolume `json:"volumes"`
}

// statefulSetVolumes serves the PVCs of a StatefulSet's
// volumeClaimTemplates, <template>-<name>-<ordinal>, with the usage of
// their volumes and whether the Pod of their ordinal is stored.
func (s *Server) statefulSetVolumes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	self, data, err := s.Store.ObjectByUID(ctx, r.PathValue("uid"))
	if err != nil {
		s.fail(w, err)
		return
	}
	res := statefulVolumes{Volumes: []StatefulVolume{}}
	claims := statefulClaims(formatGR(self.GVR.Group, self.GVR.Resource), data)
	if claims == nil {
		s.writeJSON(w, res)
		return
	}
	volumes, _, note, err := s.volumeList(ctx, s.now())
	if err != nil {
		s.fail(w, err)
		return
	}
	res.Note = note
	pods := map[string]bool{}
	if self.DeletedAt.IsZero() {
		err = s.Store.LiveObjectsIn(ctx, podResource, self.Namespace, func(row store.ObjectRow, _ []byte) error {
			pods[row.Name] = true
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	for _, v := range volumes {
		if v.Namespace != self.Namespace {
			continue
		}
		template, ordinal, ok := claimOf(v.PVC, self.Name, claims.Templates)
		if !ok {
			continue
		}
		res.Volumes = append(res.Volumes, StatefulVolume{
			Volume: v, Template: template, Ordinal: ordinal, NoPod: !pods[self.Name+"-"+strconv.Itoa(ordinal)],
		})
	}
	s.writeJSON(w, res)
}

// claimOf: whether pvc is <template>-<statefulset>-<ordinal> of one of
// templates, which and the ordinal (written as the controller writes it:
// no sign, no leading zero).
func claimOf(pvc, statefulset string, templates []string) (string, int, bool) {
	for _, t := range templates {
		rest, ok := strings.CutPrefix(pvc, t+"-"+statefulset+"-")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(rest)
		if err == nil && n >= 0 && strconv.Itoa(n) == rest {
			return t, n, true
		}
	}
	return "", 0, false
}

package web

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/triage"
)

// evidenceWindow: the condition history evidence looks at, like the
// default of konmon triage --history-window.
const evidenceWindow = 24 * time.Hour

// evidenceCache keeps the evidence of the open findings a minute: it
// reads the conditions of all objects of the types.
type evidenceCache struct {
	mu     sync.Mutex
	at     time.Time
	result map[string]triage.Evidence
}

// evidence serves what the condition history says about each open finding
// of the conditions check, by finding id: likely real, possibly normal for
// the type, possibly informational (like konmon triage).
func (s *Server) evidence(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	s.evidenceCache.mu.Lock()
	defer s.evidenceCache.mu.Unlock()
	if s.evidenceCache.result != nil && now.Sub(s.evidenceCache.at) < time.Minute && !now.Before(s.evidenceCache.at) {
		s.writeJSON(w, s.evidenceCache.result)
		return
	}
	ctx := r.Context()
	open, err := s.Store.FindingsAt(ctx, now)
	if err != nil {
		s.fail(w, err)
		return
	}
	// The groups of konmon triage: findings of one check, type,
	// condition, status and reason.
	type group struct {
		triage.Group
		ids []int64
	}
	groups := map[string]*group{}
	resources := map[string]bool{}
	for i := range open {
		f := &open[i].Finding
		if f.Check != "conditions" || f.Condition == "" || f.GVR.Resource == "" {
			continue
		}
		resource := checks.FormatResource(f.GVR.GroupResource())
		status, reason := f.Details["status"], f.Details["reason"]
		key := strings.Join([]string{resource, f.Condition, status, reason}, "|")
		g, ok := groups[key]
		if !ok {
			g = &group{Group: triage.Group{Check: f.Check, Resource: resource, Condition: f.Condition, Status: status}}
			groups[key] = g
		}
		g.UIDs = append(g.UIDs, f.UID)
		g.ids = append(g.ids, open[i].ID)
		resources[resource] = true
	}
	result := map[string]triage.Evidence{}
	if len(groups) > 0 {
		h, err := triage.LoadHistory(ctx, s.Store, resources, now.Add(-evidenceWindow))
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, g := range groups {
			ev := h.Assess(g.Group, now)
			if ev.Verdict == "" {
				continue
			}
			for _, id := range g.ids {
				result[strconv.FormatInt(id, 10)] = ev
			}
		}
	}
	s.evidenceCache.at, s.evidenceCache.result = now, result
	s.writeJSON(w, result)
}

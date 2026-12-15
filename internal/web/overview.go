package web

import (
	"cmp"
	"net/http"
	"slices"
	"time"
)

// overview is the state of the cluster on one screen.
type overview struct {
	Now       time.Time `json:"now"`
	LastWrite time.Time `json:"lastWrite,omitzero"`
	LastSeen  time.Time `json:"lastSeen,omitzero"`

	// Levels: open findings by level (not those of ignore rules);
	// Checks: the checks with open findings, the worst first.
	Levels map[string]int `json:"levels"`
	Checks []checkCount   `json:"checks"`
	// Opened24h: findings opened in the last day.
	Opened24h int `json:"opened24h"`

	Pods        int   `json:"pods"`
	PodProblems []Pod `json:"podProblems"`
	// Restarted24h: Pods with a container which terminated in the last
	// day (not by a reboot of the node).
	Restarted24h int `json:"restarted24h"`

	Nodes []NodeRow `json:"nodes"`

	// Volumes: mounted volumes; FullVolumes: the fullest, below 20% free
	// or full within 7 days at their growth.
	Volumes     int      `json:"volumes"`
	FullVolumes []Volume `json:"fullVolumes"`
	VolumeNote  string   `json:"volumeNote,omitempty"`

	Changes1h  int `json:"changes1h"`
	Changes24h int `json:"changes24h"`
}

type checkCount struct {
	Check string `json:"check"`
	Worst string `json:"worst"`
	Count int    `json:"count"`
}

// maxListed: the overview lists at most this many Pods and volumes.
const maxListed = 8

var levelRank = map[string]int{"CRIT": 0, "UNKNOWN": 1, "WARN": 2, "INFO": 3}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	o := overview{Now: now, Levels: map[string]int{}, Checks: []checkCount{}, PodProblems: []Pod{}, FullVolumes: []Volume{}}
	var err error
	if o.LastWrite, err = s.Store.LastWrite(ctx); err != nil {
		s.fail(w, err)
		return
	}
	open, err := s.Store.FindingsAt(ctx, now)
	if err != nil {
		s.fail(w, err)
		return
	}
	checks := map[string]*checkCount{}
	for i := range open {
		f := &open[i].Finding
		if open[i].LastSeen.After(o.LastSeen) {
			o.LastSeen = open[i].LastSeen
		}
		if s.Config != nil && s.Config.Ignored(f, now) != nil {
			continue
		}
		level := f.Level()
		o.Levels[level]++
		c, ok := checks[f.Check]
		if !ok {
			c = &checkCount{Check: f.Check, Worst: level}
			checks[f.Check] = c
		}
		c.Count++
		if levelRank[level] < levelRank[c.Worst] {
			c.Worst = level
		}
	}
	for _, c := range checks {
		o.Checks = append(o.Checks, *c)
	}
	slices.SortFunc(o.Checks, func(a, b checkCount) int {
		return cmp.Or(cmp.Compare(levelRank[a.Worst], levelRank[b.Worst]), cmp.Compare(b.Count, a.Count), cmp.Compare(a.Check, b.Check))
	})
	opened, err := s.Store.OpenedBetween(ctx, now.Add(-24*time.Hour), now)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, n := range opened {
		o.Opened24h += n
	}

	pods, err := s.podList(ctx, podFilter{})
	if err != nil {
		s.fail(w, err)
		return
	}
	o.Pods = len(pods)
	for _, p := range pods {
		if !p.LastTerminatedAt.IsZero() && now.Sub(p.LastTerminatedAt) < 24*time.Hour && !p.ByReboot {
			o.Restarted24h++
		}
		if !podHealthy(p) {
			o.PodProblems = append(o.PodProblems, p)
		}
	}
	slices.SortFunc(o.PodProblems, func(a, b Pod) int { return cmp.Compare(b.Restarts, a.Restarts) })
	o.PodProblems = o.PodProblems[:min(len(o.PodProblems), maxListed)]

	if o.Nodes, err = s.nodeRows(ctx); err != nil {
		s.fail(w, err)
		return
	}

	volumes, _, note, err := s.volumeList(ctx, now)
	if err != nil {
		s.fail(w, err)
		return
	}
	o.VolumeNote = note
	for _, v := range volumes {
		if !v.Mounted {
			continue
		}
		o.Volumes++
		low := v.FreePercent != nil && *v.FreePercent < 20 || v.InodesFreePercent != nil && *v.InodesFreePercent < 20
		soon := v.FullAt != nil && v.FullAt.Sub(now) < 7*24*time.Hour
		if (low || soon) && len(o.FullVolumes) < maxListed {
			o.FullVolumes = append(o.FullVolumes, v) // the fullest first
		}
	}

	if o.Changes1h, err = s.Store.CountChanges(ctx, now.Add(-time.Hour)); err != nil {
		s.fail(w, err)
		return
	}
	if o.Changes24h, err = s.Store.CountChanges(ctx, now.Add(-24*time.Hour)); err != nil {
		s.fail(w, err)
		return
	}
	s.writeJSON(w, o)
}

// podHealthy: running with all containers ready, or completed.
func podHealthy(p Pod) bool {
	return p.Status == "Running" && p.Ready == p.Containers || p.Status == "Completed"
}

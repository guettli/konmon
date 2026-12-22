package web

import (
	"cmp"
	"context"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

// overview is the state of the cluster on one screen.
type overview struct {
	Now       time.Time `json:"now"`
	LastWrite time.Time `json:"lastWrite,omitzero"`

	// Levels: open findings by level (not those of ignore rules);
	// Checks: the checks with open findings, the worst first.
	Levels map[string]int `json:"levels"`
	Checks []checkCount   `json:"checks"`
	// Opened24h: findings opened in the last day (also those of ignore
	// rules).
	Opened24h int `json:"opened24h"`

	// PodProblems: the first maxListed of PodProblemCount Pods with
	// problems, the most restarted and the newest first; Failed Pods of
	// Jobs (kept by failedJobsHistoryLimit) last.
	Pods            int   `json:"pods"`
	PodProblems     []Pod `json:"podProblems"`
	PodProblemCount int   `json:"podProblemCount"`
	// Restarted24h: Pods with a container which terminated in the last
	// day (not by a reboot of the node).
	Restarted24h int `json:"restarted24h"`

	Nodes []NodeRow `json:"nodes"`

	// Volumes: mounted volumes; FullVolumes: the fullest, below 20% free
	// or full within 7 days at their growth.
	Volumes     int      `json:"volumes"`
	FullVolumes []Volume `json:"fullVolumes"`
	VolumeNote  string   `json:"volumeNote,omitempty"`

	// Hot: the namespaces where findings (WARN and above, not ignored)
	// opened or containers terminated in the last hour, the busiest first.
	Hot []hotNamespace `json:"hot"`

	Changes1h  int `json:"changes1h"`
	Changes24h int `json:"changes24h"`

	// Coverage: what the database holds, per table: usage and
	// volume_usage count hours with samples.
	Coverage []coverage `json:"coverage"`
	// DBBytes: the size of the database file (0 if not known).
	DBBytes int64 `json:"dbBytes,omitempty"`
}

type hotNamespace struct {
	Namespace  string `json:"namespace"`
	Opened     int    `json:"opened"`
	Terminated int    `json:"terminated"`
}

type coverage struct {
	Table  string    `json:"table"`
	Oldest time.Time `json:"oldest,omitzero"`
	Newest time.Time `json:"newest,omitzero"`
	Rows   int       `json:"rows"`
}

type checkCount struct {
	Check string `json:"check"`
	Worst string `json:"worst"`
	Count int    `json:"count"`
}

// maxListed: the overview lists at most this many Pods and volumes.
const maxListed = 8

var levelRank = map[string]int{"CRIT": 0, "UNKNOWN": 1, "WARN": 2, "GUESS": 3, "INFO": 4}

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
	o.PodProblemCount = len(o.PodProblems)
	if o.Hot, err = s.hotNamespaces(ctx, now, pods); err != nil {
		s.fail(w, err)
		return
	}
	oldJob := func(p Pod) int {
		if p.Phase == "Failed" && (strings.HasPrefix(p.Owner, "Job/") || strings.HasPrefix(p.Owner, "CronJob/")) {
			return 1
		}
		return 0
	}
	slices.SortFunc(o.PodProblems, func(a, b Pod) int {
		return cmp.Or(cmp.Compare(oldJob(a), oldJob(b)), cmp.Compare(b.Restarts, a.Restarts), b.CreatedAt.Compare(a.CreatedAt))
	})
	o.PodProblems = o.PodProblems[:min(len(o.PodProblems), maxListed)]

	if o.Nodes, err = s.nodeRows(ctx, pods); err != nil {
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
	cov, err := s.Store.Coverage(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, c := range cov {
		o.Coverage = append(o.Coverage, coverage{Table: c.Table, Oldest: c.Oldest, Newest: c.Newest, Rows: c.Rows})
	}
	// With the write-ahead log, which can be large on a busy database.
	for _, path := range []string{s.DB, s.DB + "-wal"} {
		if info, err := os.Stat(path); err == nil {
			o.DBBytes += info.Size()
		}
	}
	s.writeJSON(w, o)
}

// podHealthy: running with all containers ready, or completed.
func podHealthy(p Pod) bool {
	return p.Status == "Running" && p.Ready == p.Containers || p.Status == "Completed"
}

// hotNamespaces: per namespace the findings (WARN and above, not ignored)
// opened and the Pods with a container terminated (not by a reboot) in
// the hour before now; the busiest first, at most maxListed.
func (s *Server) hotNamespaces(ctx context.Context, now time.Time, pods []Pod) ([]hotNamespace, error) {
	from := now.Add(-time.Hour)
	rows, err := s.Store.FindingsOpenedSince(ctx, from)
	if err != nil {
		return nil, err
	}
	byNS := map[string]*hotNamespace{}
	get := func(ns string) *hotNamespace {
		h := byNS[ns]
		if h == nil {
			h = &hotNamespace{Namespace: ns}
			byNS[ns] = h
		}
		return h
	}
	for i := range rows {
		f := &rows[i]
		// As on the namespace page: by level (an info condition which is
		// Unknown counts, a guessed one does not), ignore rules as of now.
		if l := f.Finding.Level(); l == "INFO" || l == "GUESS" {
			continue
		}
		if s.Config != nil && s.Config.Ignored(&f.Finding, now) != nil {
			continue
		}
		get(f.Finding.Namespace).Opened++
	}
	for _, p := range pods {
		if !p.LastTerminatedAt.IsZero() && !p.LastTerminatedAt.Before(from) && !p.ByReboot {
			get(p.Namespace).Terminated++
		}
	}
	hot := make([]hotNamespace, 0, len(byNS))
	for _, h := range byNS {
		hot = append(hot, *h)
	}
	slices.SortFunc(hot, func(a, b hotNamespace) int {
		return cmp.Or(cmp.Compare(b.Opened+b.Terminated, a.Opened+a.Terminated), cmp.Compare(a.Namespace, b.Namespace))
	})
	if len(hot) > maxListed {
		hot = hot[:maxListed]
	}
	return hot, nil
}

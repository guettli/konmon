// Package triage judges findings of the conditions check with the
// condition history konmon recorded: likely real, possibly normal for the
// type, possibly informational. Used by konmon triage and konmon web.
package triage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/guettli/konmon/internal/store"
)

// Verdicts of the condition history about a group of findings, in the order
// triage shows them.
const (
	VerdictFalsePositive = "possibly normal for this type"
	VerdictInformational = "possibly informational"
	VerdictNone          = ""
	VerdictReal          = "likely real"
)

func VerdictRank(v string) int {
	switch v {
	case VerdictFalsePositive:
		return 0
	case VerdictInformational:
		return 1
	case VerdictReal:
		return 3
	}
	return 2
}

// Evidence is what the condition history says about a group.
type Evidence struct {
	Verdict string `json:"verdict,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Group is a group of findings of the conditions check with the same
// resource, condition types (joined by "/") and status.
type Group struct {
	Check, Resource, Condition, Status string
	// UIDs of the objects of the findings.
	UIDs []string
}

// VerdictRank orders verdicts as triage shows them.

// Thresholds of assess.
const (
	// constantFor: a condition which has had its "bad" status this long on
	// every object of the type, while they are Ready, is probably healthy.
	constantFor = 24 * time.Hour
	// flappingChanges: this many status changes per object in the window
	// while Ready stays True: informational.
	flappingChanges = 6
	// correlatedWithin: Ready went bad this soon after the condition.
	correlatedWithin = 10 * time.Minute
)

// ObjectConditions are the current conditions of one object.
type ObjectConditions struct {
	UID        string
	Conditions map[string]store.Condition // by type
}

// History is the history konmon recorded, for assess.
type History struct {
	// Objects by resource.group, only those with status.conditions.
	Objects map[string][]ObjectConditions
	Rows    map[string][]store.HistoryRow // by uid
	Since   time.Time
}

// loadHistory reads the current conditions of the objects of the resource
// types and the condition history since since.
func LoadHistory(ctx context.Context, st *store.Store, resources map[string]bool, since time.Time) (*History, error) {
	h := &History{Objects: map[string][]ObjectConditions{}, Since: since}
	err := st.Objects(ctx, func(ref store.ObjectRef, object []byte) error {
		resource := ref.GVR.Resource
		if ref.GVR.Group != "" {
			resource += "." + ref.GVR.Group
		}
		if !resources[resource] {
			return nil
		}
		var obj struct {
			Status struct {
				Conditions []store.Condition `json:"conditions"`
			} `json:"status"`
		}
		if err := json.Unmarshal(object, &obj); err != nil {
			return nil //nolint:nilerr // status.conditions of another shape: no evidence, not an error
		}
		if len(obj.Status.Conditions) == 0 {
			return nil
		}
		oc := ObjectConditions{UID: ref.UID, Conditions: map[string]store.Condition{}}
		for _, c := range obj.Status.Conditions {
			oc.Conditions[c.Type] = c
		}
		h.Objects[resource] = append(h.Objects[resource], oc)
		return nil
	})
	if err != nil {
		return nil, err
	}
	h.Rows, err = st.ConditionHistorySince(ctx, since)
	return h, err
}

// Assess judges a group of conditions findings with the history. It is
// deliberately cautious: a wrong "possibly normal" could make somebody
// silence a real outage.
//
//   - possibly normal: every object of the group has the status for every
//     type of the group since more than a day (the newest transition), all
//     of them have Ready=True, and every object of the type in the cluster
//     has this status; at least 2 objects, not for status Unknown.
//   - possibly informational: the type changes often while Ready stays True
//     on all objects of the group during the whole window.
//   - likely real: Ready became unhealthy shortly after the type got the
//     status, on any object of the group.
func (h *History) Assess(g Group, now time.Time) Evidence {
	if g.Check != "conditions" || g.Condition == "" || h == nil {
		return Evidence{}
	}
	types := strings.Split(g.Condition, "/")
	inGroup := map[string]bool{}
	for _, uid := range g.UIDs {
		inGroup[uid] = true
	}
	var objects []ObjectConditions // of the group, known to the store
	for _, o := range h.Objects[g.Resource] {
		if inGroup[o.UID] {
			objects = append(objects, o)
		}
	}
	if len(objects) == 0 {
		return Evidence{}
	}
	what := fmt.Sprintf("%s=%s", g.Condition, g.Status)

	correlated, flapping := 0, 0
	allReady, readyStable := true, true
	var newest time.Time
	for _, o := range objects {
		ready, hasReady := o.Conditions["Ready"]
		if !hasReady || ready.Status != "True" || slices.Contains(types, "Ready") {
			allReady = false
		}
		objFlaps, objCorrelated := true, false
		for _, typ := range types {
			c, ok := o.Conditions[typ]
			if !ok || c.Status != g.Status {
				allReady = false // the store is older or newer than the findings
				continue
			}
			t, err := time.Parse(time.RFC3339, c.LastTransitionTime)
			if err != nil {
				allReady = false
			} else if t.After(newest) {
				newest = t
			}
			n, corr, readyBad := h.changes(o.UID, typ, g.Status)
			if corr {
				objCorrelated = true
			}
			if readyBad {
				readyStable = false
			}
			if n < flappingChanges {
				objFlaps = false
			}
		}
		if objFlaps {
			flapping++
		}
		if objCorrelated {
			correlated++
		}
	}
	if correlated > 0 {
		return Evidence{VerdictReal, fmt.Sprintf("Ready became unhealthy within %s after %s on %d of %s",
			RoundDuration(correlatedWithin), what, correlated, plural(len(objects), "object"))}
	}
	// The other verdicts speak about every object of the group: not when
	// the store does not know some of them (another --exclude-namespace).
	if (g.Status != "True" && g.Status != "False") || len(objects) < len(inGroup) {
		return Evidence{}
	}
	sameEverywhere := true
	for _, o := range h.Objects[g.Resource] {
		for _, typ := range types {
			if c, ok := o.Conditions[typ]; ok {
				if c.Status != g.Status {
					sameEverywhere = false
				}
			}
		}
	}
	switch {
	case allReady && sameEverywhere && len(objects) >= 2 && !newest.IsZero() && now.Sub(newest) >= constantFor:
		return Evidence{VerdictFalsePositive, fmt.Sprintf("%s on all %s of %s for at least %s, all of them Ready=True",
			what, plural(len(objects), "object"), g.Resource, RoundDuration(now.Sub(newest)))}
	case allReady && readyStable && flapping == len(objects):
		return Evidence{VerdictInformational, fmt.Sprintf("%s changed at least %d times on each of %s in %s while Ready stayed True",
			g.Condition, flappingChanges, plural(len(objects), "object"), RoundDuration(now.Sub(h.Since)))}
	}
	return Evidence{}
}

// changes counts the status changes of a condition type of one object, and
// reports whether Ready became unhealthy shortly after the type got status
// (a change from True, or the first Ready row of the window: a reason
// change while Ready stays False is not), and whether Ready was unhealthy
// at any time of the window.
func (h *History) changes(uid, typ, status string) (n int, correlated, readyBad bool) {
	var last, lastReady string
	var badAt time.Time
	for _, r := range h.Rows[uid] {
		if r.Change == "removed" {
			continue // carries the old status
		}
		switch r.Type {
		case typ:
			if last != "" && r.Status != last {
				n++
			}
			last = r.Status
			if r.Status == status {
				badAt = r.ObservedAt
			}
		case "Ready":
			wasHealthy := lastReady == "" || lastReady == "True"
			lastReady = r.Status
			if r.Status == "True" {
				continue
			}
			readyBad = true
			if typ != "Ready" && wasHealthy && !badAt.IsZero() && !r.ObservedAt.Before(badAt) && r.ObservedAt.Sub(badAt) <= correlatedWithin {
				correlated = true
			}
		}
	}
	return n, correlated, readyBad
}

// RoundDuration is "3d", "5h" or "12m".
func RoundDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

// plural is "1 object" or "2 objects".
func plural(n int, what string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, what)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

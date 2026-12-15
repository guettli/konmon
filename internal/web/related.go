package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/config"
)

// maxOwned is the number of owned objects the object page lists.
const maxOwned = 200

type related struct {
	// Owners: the objects in the ownerReferences, the controller first;
	// Missing: those which are not stored (by "Kind name").
	Owners  []Object `json:"owners"`
	Missing []string `json:"missing"`
	Owned   []Object `json:"owned"`
	// More: more owned objects than listed.
	More bool `json:"more,omitempty"`
}

// related serves the owners of an object and the objects it owns.
func (s *Server) related(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := r.PathValue("uid")
	self, data, err := s.Store.ObjectByUID(ctx, uid)
	if err != nil {
		s.fail(w, err)
		return
	}
	var obj struct {
		Metadata struct {
			OwnerReferences []struct {
				Kind       string `json:"kind"`
				Name       string `json:"name"`
				UID        string `json:"uid"`
				Controller bool   `json:"controller"`
			} `json:"ownerReferences"`
		} `json:"metadata"`
	}
	_ = json.Unmarshal(data, &obj)
	refs := obj.Metadata.OwnerReferences
	slices.SortStableFunc(refs, func(a, b struct {
		Kind       string `json:"kind"`
		Name       string `json:"name"`
		UID        string `json:"uid"`
		Controller bool   `json:"controller"`
	},
	) int {
		switch {
		case a.Controller && !b.Controller:
			return -1
		case b.Controller && !a.Controller:
			return 1
		}
		return 0
	})
	res := related{Owners: []Object{}, Missing: []string{}, Owned: []Object{}}
	for _, ref := range refs {
		row, _, err := s.Store.ObjectByUID(ctx, ref.UID)
		if err != nil {
			res.Missing = append(res.Missing, ref.Kind+" "+ref.Name)
			continue
		}
		res.Owners = append(res.Owners, toObject(&row))
	}
	owned, err := s.Store.OwnedBy(ctx, uid, self.Namespace, false, maxOwned+1)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(owned) > maxOwned {
		owned, res.More = owned[:maxOwned], true
	}
	for i := range owned {
		res.Owned = append(res.Owned, toObject(&owned[i]))
	}
	s.writeJSON(w, res)
}

// RuleOption is an ignore rule which would hide a finding.
type RuleOption struct {
	Label string `json:"label"`
	YAML  string `json:"yaml"`
	// Matches: the open findings it would hide now (this one included).
	Matches int `json:"matches"`
}

// rules serves ignore rules for a finding, from narrow to wide, like
// 'konmon triage' offers them, with the open findings each would hide.
func (s *Server) rules(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "not a finding id", http.StatusBadRequest)
		return
	}
	row, err := s.Store.FindingByID(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	now := s.now()
	open, err := s.Store.FindingsAt(ctx, now)
	if err != nil {
		s.fail(w, err)
		return
	}
	f := &row.Finding
	q := config.GlobQuote
	resource := ""
	if f.GVR.Resource != "" {
		resource = checks.FormatResource(f.GVR.GroupResource())
	}
	type option struct {
		label string
		rule  config.IgnoreRule
	}
	var options []option
	if f.Check == checks.ErrorCheck {
		options = append(options, option{"only failures of check " + f.Key, config.IgnoreRule{Check: f.Check, Key: q(f.Key)}})
	} else {
		options = append(options, option{"only this finding", config.IgnoreRule{
			Check: q(f.Check), Resource: q(resource), Namespace: q(f.Namespace), Name: q(f.Name),
			Key: q(f.Key), Condition: q(f.Condition), Container: q(f.Container),
		}})
		same := config.IgnoreRule{Check: q(f.Check), Resource: q(resource), Condition: q(f.Condition)}
		if f.Check == "conditions" && f.Condition != "" {
			same.Message = config.ConditionMessage(f.Condition, f.Details["status"], f.Details["reason"])
		}
		if f.Namespace != "" {
			ns := same
			ns.Namespace = q(f.Namespace)
			options = append(options, option{"these findings in namespace " + f.Namespace, ns})
		}
		options = append(options, option{"these findings everywhere", same})
		options = append(options, option{"every finding of check " + f.Check, config.IgnoreRule{Check: q(f.Check)}})
	}
	result := []RuleOption{}
	var kept []config.IgnoreRule
	for _, o := range options {
		rule := o.rule
		rule.Comment = "-"
		if rule.Compile() != nil || slices.ContainsFunc(kept, func(k config.IgnoreRule) bool { return sameRule(&k, &rule) }) {
			continue
		}
		kept = append(kept, rule)
		n := 0
		for i := range open {
			// What the config hides already is not counted again.
			if s.Config != nil && s.Config.Ignored(&open[i].Finding, now) != nil {
				continue
			}
			if rule.Match(&open[i].Finding, now) {
				n++
			}
		}
		rule.Comment = "TODO: why this is fine"
		rule.Until = now.AddDate(0, 3, 0).UTC().Format(time.DateOnly)
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		// A list item, to add under ignore: in the config file.
		if err := enc.Encode([]config.IgnoreRule{rule}); err != nil {
			s.fail(w, fmt.Errorf("rule as YAML: %w", err))
			return
		}
		result = append(result, RuleOption{Label: o.label, YAML: buf.String(), Matches: n})
	}
	s.writeJSON(w, result)
}

func sameRule(a, b *config.IgnoreRule) bool {
	return a.Check == b.Check && a.Resource == b.Resource && a.Namespace == b.Namespace && a.Name == b.Name &&
		a.Condition == b.Condition && a.Container == b.Container && a.Key == b.Key && a.Message == b.Message
}

// NamespaceSummary is the state of a namespace.
type NamespaceSummary struct {
	Namespace string `json:"namespace"`
	Objects   int    `json:"objects"`
	// Changes in the last day.
	Changes int `json:"changes"`
	// Levels: open findings by level (not those of ignore rules).
	Levels map[string]int `json:"levels"`
}

// namespaces serves a summary per namespace ("" for cluster-scoped
// objects).
func (s *Server) namespaces(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	counts, err := s.Store.NamespaceCounts(ctx, now.Add(-24*time.Hour))
	if err != nil {
		s.fail(w, err)
		return
	}
	open, err := s.Store.FindingsAt(ctx, now)
	if err != nil {
		s.fail(w, err)
		return
	}
	byNS := map[string]*NamespaceSummary{}
	get := func(ns string) *NamespaceSummary {
		n, ok := byNS[ns]
		if !ok {
			n = &NamespaceSummary{Namespace: ns, Levels: map[string]int{}}
			byNS[ns] = n
		}
		return n
	}
	for ns, c := range counts {
		n := get(ns)
		n.Objects, n.Changes = c.Objects, c.Changes
	}
	for i := range open {
		f := &open[i].Finding
		if s.Config != nil && s.Config.Ignored(f, now) != nil {
			continue
		}
		get(f.Namespace).Levels[f.Level()]++
	}
	result := make([]NamespaceSummary, 0, len(byNS))
	for _, n := range byNS {
		result = append(result, *n)
	}
	slices.SortFunc(result, func(a, b NamespaceSummary) int {
		if a.Namespace < b.Namespace {
			return -1
		}
		if a.Namespace > b.Namespace {
			return 1
		}
		return 0
	})
	s.writeJSON(w, result)
}

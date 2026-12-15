package cmd

import (
	"context"
	"time"

	"github.com/guettli/konmon/internal/store"
	evidencepkg "github.com/guettli/konmon/internal/triage"
)

// The evidence of the condition history lives in internal/triage, shared
// with konmon web.
const (
	verdictFalsePositive = evidencepkg.VerdictFalsePositive
	verdictInformational = evidencepkg.VerdictInformational
	verdictNone          = evidencepkg.VerdictNone
	verdictReal          = evidencepkg.VerdictReal
)

var (
	verdictRank   = evidencepkg.VerdictRank
	roundDuration = evidencepkg.RoundDuration
)

type (
	evidence         = evidencepkg.Evidence
	historyData      = evidencepkg.History
	objectConditions = evidencepkg.ObjectConditions
)

func loadHistory(ctx context.Context, st *store.Store, resources map[string]bool, since time.Time) (*historyData, error) {
	return evidencepkg.LoadHistory(ctx, st, resources, since)
}

// assess judges a group of findings with the history, see
// evidencepkg.History.Assess.
func assess(h *historyData, g *triageGroup, now time.Time) evidence {
	uids := make([]string, 0, len(g.findings))
	for _, f := range g.findings {
		uids = append(uids, f.UID)
	}
	return h.Assess(evidencepkg.Group{Check: g.check, Resource: g.resource, Condition: g.condition, Status: g.status, UIDs: uids}, now)
}

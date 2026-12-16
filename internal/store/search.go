package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/guettli/konmon/internal/checks"
)

// The full-text search scans the stored rows (no index): the callers
// match the decoded rows. pre, if not "", is a cheap filter first: only
// rows whose text contains it (ASCII case-insensitive), so pre must be
// lowercase ASCII without characters JSON escapes (", \, <, >, &).

// SearchObjects calls fn with each object (deleted ones too) of namespace
// and kind (case-insensitive; all if "") whose JSON contains pre, the live ones first and
// CustomResourceDefinitions (their schemas describe everything) last, until
// fn returns false.
func (s *Store) SearchObjects(ctx context.Context, pre, namespace, kind string, fn func(ObjectRow, []byte) bool) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT uid, api_group, api_version, resource, kind, namespace, name, first_seen, updated_at, deleted_at, object
		FROM objects
		WHERE (? = '' OR instr(lower(object), ?) > 0) AND (? = '' OR namespace = ?) AND (? = '' OR lower(kind) = lower(?))
		ORDER BY deleted_at IS NOT NULL, resource = 'customresourcedefinitions', api_group, resource, namespace, name`,
		pre, pre, namespace, namespace, kind, kind)
	if err != nil {
		return fmt.Errorf("search objects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r ObjectRow
		var first, updated int64
		var deleted sql.NullInt64
		var object []byte
		if err := rows.Scan(&r.UID, &r.GVR.Group, &r.GVR.Version, &r.GVR.Resource, &r.Kind, &r.Namespace, &r.Name,
			&first, &updated, &deleted, &object); err != nil {
			return err
		}
		r.FirstSeen, r.UpdatedAt, r.DeletedAt = fromMS(first), fromMS(updated), fromNullMS(deleted)
		if !fn(r, object) {
			return nil
		}
	}
	return rows.Err()
}

// ConditionHit is a stored condition change with its object.
type ConditionHit struct {
	HistoryRow
	ObjectRef
}

// SearchConditions calls fn with each stored condition change (the Events
// page) whose type, status, reason, message or object (kind, namespace,
// name) contains pre, newest first, until
// fn returns false. The object is empty if it is not stored any more.
func (s *Store) SearchConditions(ctx context.Context, pre string, fn func(ConditionHit) bool) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT h.uid, h.observed_at, h.change, h.type, h.status, h.reason, h.message, h.last_transition_time,
			coalesce(o.api_group, ''), coalesce(o.api_version, ''), coalesce(o.resource, ''), coalesce(o.kind, ''),
			coalesce(o.namespace, ''), coalesce(o.name, '')
		FROM condition_history h LEFT JOIN objects o ON o.uid = h.uid
		WHERE ? = '' OR instr(lower(h.type || ' ' || h.status || ' ' || h.reason || ' ' || h.message || ' ' ||
			coalesce(o.kind, '') || ' ' || coalesce(o.namespace, '') || ' ' || coalesce(o.name, '')), ?) > 0
		ORDER BY h.observed_at DESC, h.id DESC`, pre, pre)
	if err != nil {
		return fmt.Errorf("search condition history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var h ConditionHit
		var observed int64
		if err := rows.Scan(&h.UID, &observed, &h.Change, &h.Type, &h.Status, &h.Reason, &h.Message,
			&h.LastTransitionTime, &h.GVR.Group, &h.GVR.Version, &h.GVR.Resource, &h.Kind, &h.Namespace,
			&h.Name); err != nil {
			return err
		}
		h.ObservedAt = fromMS(observed)
		if !fn(h) {
			return nil
		}
	}
	return rows.Err()
}

// SearchFindings calls fn with each stored finding (open and resolved)
// whose JSON contains pre, the open ones first, then the newest, until fn
// returns false.
func (s *Store) SearchFindings(ctx context.Context, pre string, fn func(FindingRow) bool) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, key, finding, first_seen, last_seen, resolved_at FROM findings
		WHERE ? = '' OR instr(lower(finding), ?) > 0
		ORDER BY resolved_at IS NOT NULL, coalesce(resolved_at, last_seen) DESC, id DESC`, pre, pre)
	if err != nil {
		return fmt.Errorf("search findings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r FindingRow
		var data string
		var first, last int64
		var resolved sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Key, &data, &first, &last, &resolved); err != nil {
			return err
		}
		var f checks.Finding
		if err := decodeFinding(data, &f); err != nil {
			continue
		}
		r.Finding, r.FirstSeen, r.LastSeen, r.ResolvedAt = f, fromMS(first), fromMS(last), fromNullMS(resolved)
		if !fn(r) {
			return nil
		}
	}
	return rows.Err()
}

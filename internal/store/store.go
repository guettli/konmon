// Package store keeps the local copy of the cluster in SQLite: the latest
// version of every object, optional revisions, the history of condition
// changes, and findings (unhealthy states) with the time they were open.
package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	_ "modernc.org/sqlite" // database/sql driver "sqlite"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/usage"
)

// schemaVersion changes only for incompatible changes: a konmon refuses a
// database of a newer version, so a bump breaks rolling back a release.
// Additive tables (usage) are created IF NOT EXISTS on every Open instead.
const schemaVersion = 2

const schemaSQL = `
CREATE TABLE objects (
	uid              TEXT PRIMARY KEY,
	api_group        TEXT NOT NULL,
	api_version      TEXT NOT NULL,
	resource         TEXT NOT NULL,
	kind             TEXT NOT NULL,
	namespace        TEXT NOT NULL,
	name             TEXT NOT NULL,
	resource_version TEXT NOT NULL,
	hash             TEXT NOT NULL,
	object           TEXT NOT NULL,
	first_seen       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL,
	deleted_at       INTEGER
);
CREATE INDEX objects_by_name ON objects(resource, namespace, name);
CREATE INDEX objects_by_group_resource ON objects(api_group, resource);

CREATE TABLE revisions (
	uid              TEXT NOT NULL,
	resource_version TEXT NOT NULL,
	observed_at      INTEGER NOT NULL,
	object_gz        BLOB NOT NULL
);
CREATE INDEX revisions_by_uid ON revisions(uid, observed_at);
CREATE INDEX revisions_by_time ON revisions(observed_at);

-- The current conditions of each object, used to detect changes.
CREATE TABLE conditions (
	uid                  TEXT NOT NULL,
	type                 TEXT NOT NULL,
	status               TEXT NOT NULL,
	reason               TEXT NOT NULL,
	message              TEXT NOT NULL,
	last_transition_time TEXT NOT NULL,
	PRIMARY KEY (uid, type)
);

-- One row per observed change of a condition.
CREATE TABLE condition_history (
	id                   INTEGER PRIMARY KEY,
	uid                  TEXT NOT NULL,
	observed_at          INTEGER NOT NULL,
	change               TEXT NOT NULL, -- 'set' or 'removed'
	type                 TEXT NOT NULL,
	status               TEXT NOT NULL,
	reason               TEXT NOT NULL,
	message              TEXT NOT NULL,
	last_transition_time TEXT NOT NULL
);
CREATE INDEX condition_history_by_uid ON condition_history(uid, observed_at);
CREATE INDEX condition_history_by_time ON condition_history(observed_at);

-- One row per period in which a finding was open. A finding that comes back
-- after it was resolved gets a new row.
CREATE TABLE findings (
	id          INTEGER PRIMARY KEY,
	key         TEXT NOT NULL,
	uid         TEXT NOT NULL,
	check_name  TEXT NOT NULL,
	finding     TEXT NOT NULL, -- checks.Finding as JSON, latest observation
	first_seen  INTEGER NOT NULL,
	last_seen   INTEGER NOT NULL,
	resolved_at INTEGER
);
CREATE UNIQUE INDEX findings_open_key ON findings(key) WHERE resolved_at IS NULL;
CREATE INDEX findings_by_uid ON findings(uid, first_seen);
CREATE INDEX findings_by_time ON findings(first_seen, resolved_at);
`

// usageSQL is the usage table: container CPU and memory use from the
// metrics API, per workload, container and time bucket, for `konmon
// suggest-requests`. cpu_* in cores, mem_max in bytes. Added without a schema
// version bump (see schemaVersion): an older konmon ignores it.
const usageSQL = `
CREATE TABLE IF NOT EXISTS usage (
	bucket      INTEGER NOT NULL,
	namespace   TEXT NOT NULL,
	kind        TEXT NOT NULL,
	workload    TEXT NOT NULL,
	container   TEXT NOT NULL,
	samples     INTEGER NOT NULL,
	cpu_sum     REAL NOT NULL,
	cpu_max     REAL NOT NULL,
	mem_max     INTEGER NOT NULL,
	PRIMARY KEY (bucket, namespace, kind, workload, container)
);
`

// volumeUsageSQL is the volume_usage table: the usage of the volumes of
// PVCs from the kubelets, the last sample of every hour (bucket: its start;
// at: the time of the sample; uid: of the PVC, "" if not known, so a PVC
// recreated under the same name starts a new line), for the growth of
// volumes and 'konmon volumes --db'. Added without a schema version bump, like usage.
const volumeUsageSQL = `
CREATE TABLE IF NOT EXISTS volume_usage (
	bucket          INTEGER NOT NULL,
	namespace       TEXT NOT NULL,
	pvc             TEXT NOT NULL,
	uid             TEXT NOT NULL,
	at              INTEGER NOT NULL,
	node            TEXT NOT NULL,
	used_bytes      INTEGER,
	available_bytes INTEGER,
	capacity_bytes  INTEGER,
	inodes          INTEGER,
	inodes_used     INTEGER,
	inodes_free     INTEGER,
	PRIMARY KEY (namespace, pvc, bucket)
);
CREATE INDEX IF NOT EXISTS volume_usage_by_bucket ON volume_usage(bucket);
`

// objectsByNamespaceSQL indexes the objects by namespace and the deleted
// ones by time, for 'konmon web'.
// Added without a schema version bump, like usage.
const objectsByNamespaceSQL = `CREATE INDEX IF NOT EXISTS objects_by_namespace ON objects(namespace, name);
CREATE INDEX IF NOT EXISTS objects_by_deleted ON objects(deleted_at) WHERE deleted_at IS NOT NULL;`

// nodeBootsSQL is the node_boots table: every boot ID (status.nodeInfo.bootID)
// konmon saw of a Node (by uid), when it saw it first, and whether it was a
// reboot (the Node had another boot ID before; not for the first boot
// konmon saw). Pruning old rows does not change what the rest mean. Added
// without a schema version bump, like usage.
const nodeBootsSQL = `
CREATE TABLE IF NOT EXISTS node_boots (
	node_uid   TEXT NOT NULL,
	node       TEXT NOT NULL,
	boot_id    TEXT NOT NULL,
	first_seen INTEGER NOT NULL,
	reboot     INTEGER NOT NULL,
	PRIMARY KEY (node_uid, boot_id)
);
`

// Store is the SQLite database. It is safe for concurrent use, but konmon
// has exactly one writer.
type Store struct {
	db *sql.DB
	// mu serializes write transactions in this process: konmon run has two
	// writers (the monitor and the usage collector), and a SQLITE_BUSY after
	// the busy timeout would end the monitor.
	mu sync.Mutex
}

// OpenExisting opens the database of a 'konmon run' at path, read-only.
// Unlike Open it never creates or changes one: a wrong path is an error,
// not an empty history. It works on a running database (WAL) and on a copy
// in a read-only directory.
func OpenExisting(ctx context.Context, path string) (*Store, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("no konmon database: %w", err)
	}
	if info.Size() == 0 {
		return nil, fmt.Errorf("%s is not a konmon database (empty file)", path)
	}
	s, err := openReadOnly(ctx, path, "mode=ro")
	if err != nil {
		// Without write access to the directory SQLite cannot create the
		// -shm file of a WAL database. immutable skips locking (and a WAL
		// which was not checkpointed): fine for a copy.
		var errImmutable error
		if s, errImmutable = openReadOnly(ctx, path, "immutable=1"); errImmutable != nil {
			return nil, err
		}
	}
	return s, nil
}

func openReadOnly(ctx context.Context, path, mode string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?"+mode+"&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	s := &Store{db: db}
	if err := s.checkVersion(ctx, path); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Open opens (and creates or migrates) the database at path.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	s := &Store{db: db}
	if err := s.migrate(ctx, path); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, usageSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%s: create usage table: %w", path, err)
	}
	if _, err := db.ExecContext(ctx, volumeUsageSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%s: create volume_usage table: %w", path, err)
	}
	if _, err := db.ExecContext(ctx, nodeBootsSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%s: create node_boots table: %w", path, err)
	}
	if err := createCrashLogs(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%s: create crash_logs table: %w", path, err)
	}
	if _, err := db.ExecContext(ctx, secretDataSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%s: create secret_data table: %w", path, err)
	}
	if _, err := db.ExecContext(ctx, objectsByNamespaceSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%s: create index of objects by namespace: %w", path, err)
	}
	if err := s.purgeCredentials(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// purgedTypes were stored as full objects by older konmon versions, but
// hold credentials and are metadata-only now (checks.MetadataOnly): the
// tokens of Rancher.
var purgedTypes = []schema.GroupResource{
	{Group: "management.cattle.io", Resource: "tokens"},
	{Group: "management.cattle.io", Resource: "samltokens"},
	{Group: "management.cattle.io", Resource: "clusterregistrationtokens"},
}

// purgeName names the purge of purgedTypes in the purges table. Change it
// when purgedTypes gets a new type, so the purge runs again.
const purgeName = "rancher-tokens-1"

// purgesSQL records which purges are done. Added without a schema version
// bump, like usage.
const purgesSQL = `
CREATE TABLE IF NOT EXISTS purges (
	name    TEXT PRIMARY KEY,
	done_at INTEGER NOT NULL
);
`

// purgeCredentials deletes the stored objects and revisions of
// purgedTypes. Deleting is not enough: SQLite leaves deleted rows, and
// every older version of an updated row, in free pages of the file. So it
// runs VACUUM, which rewrites the file, and a checkpoint which truncates
// the WAL; only if there were such rows, or a purge was interrupted after
// its delete (the pending row in purges). A checkpoint blocked by a reader
// is an error: konmon run exits and the purge runs again at the next
// start. A database without such rows is only recorded. Findings stay: a
// finding holds no object.
func (s *Store) purgeCredentials(ctx context.Context) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, purgesSQL); err != nil {
		return fmt.Errorf("create purges table: %w", err)
	}
	pending := purgeName + "-pending"
	var done, isPending int
	err = conn.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM purges WHERE name = ?),
		(SELECT count(*) FROM purges WHERE name = ?)`, purgeName, pending).Scan(&done, &isPending)
	if err != nil {
		return fmt.Errorf("read purges: %w", err)
	}
	rows := 0
	for _, gr := range purgedTypes {
		var n int
		err := conn.QueryRowContext(ctx,
			`SELECT count(*) FROM objects WHERE api_group = ? AND resource = ?`, gr.Group, gr.Resource).Scan(&n)
		if err != nil {
			return fmt.Errorf("count %s: %w", checks.FormatResource(gr), err)
		}
		rows += n
	}
	now := time.Now().Unix()
	if rows == 0 && isPending == 0 {
		// Nothing was ever deleted: no VACUUM, which rewrites the whole file.
		if done == 0 {
			_, err = conn.ExecContext(ctx, `INSERT INTO purges (name, done_at) VALUES (?, ?)`, purgeName, now)
		}
		return err
	}
	if rows > 0 {
		// The pending row is written with the delete: a purge interrupted
		// before VACUUM runs again at the next start.
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, gr := range purgedTypes {
			for _, q := range []string{
				`DELETE FROM revisions WHERE uid IN (SELECT uid FROM objects WHERE api_group = ? AND resource = ?)`,
				`DELETE FROM objects WHERE api_group = ? AND resource = ?`,
			} {
				if _, err := tx.ExecContext(ctx, q, gr.Group, gr.Resource); err != nil {
					_ = tx.Rollback()
					return fmt.Errorf("purge %s: %w", checks.FormatResource(gr), err)
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO purges (name, done_at) VALUES (?, ?)`, pending, now); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("purge Rancher tokens: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("purge Rancher tokens: %w", err)
		}
	}
	if _, err := conn.ExecContext(ctx, "VACUUM"); err != nil {
		return fmt.Errorf("purge Rancher tokens: vacuum (needs free space of about twice the database): %w", err)
	}
	var busy, logFrames, checkpointed int
	err = conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed)
	if err != nil {
		return fmt.Errorf("purge Rancher tokens: checkpoint: %w", err)
	}
	if busy != 0 {
		return errors.New("purge Rancher tokens: the checkpoint is blocked by another reader of the database " +
			"(konmon query, findings, history or volumes with --db): stop it; the purge runs again at the next start")
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM purges WHERE name = ?`, pending); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO purges (name, done_at) VALUES (?, ?)`, purgeName, now); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// OpenLive opens the database of a running konmon run read-only, with at
// most maxConns connections. Unlike OpenExisting it never falls back to
// immutable, which would read a changing file without locks.
func OpenLive(ctx context.Context, path string, maxConns int) (*Store, error) {
	s, err := openReadOnly(ctx, path, "mode=ro")
	if err != nil {
		return nil, err
	}
	s.db.SetMaxOpenConns(maxConns)
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// version reads the schema version; 0 is an empty database.
func (s *Store) version(ctx context.Context, path string) (int, error) {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("%s: read schema version: %w", path, err)
	}
	switch {
	case version == 1:
		// Version 1 was only used before the first release, with
		// check-conditions findings.
		return 0, errors.New("database schema version 1 is from a development version of konmon: delete the database file")
	case version > schemaVersion:
		return 0, fmt.Errorf("database schema version %d is newer than this konmon (%d)", version, schemaVersion)
	}
	return version, nil
}

func (s *Store) checkVersion(ctx context.Context, path string) error {
	version, err := s.version(ctx, path)
	if err != nil {
		return err
	}
	if version != schemaVersion {
		return fmt.Errorf("%s is not a konmon database", path)
	}
	return nil
}

func (s *Store) migrate(ctx context.Context, path string) error {
	version, err := s.version(ctx, path)
	if err != nil || version == schemaVersion {
		return err
	}
	return s.Update(ctx, func(tx *Tx) error {
		if _, err := tx.tx.ExecContext(ctx, schemaSQL); err != nil {
			return fmt.Errorf("create schema: %w", err)
		}
		_, err := tx.tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
		return err
	})
}

// Tx is a write transaction.
type Tx struct {
	ctx context.Context
	tx  *sql.Tx
}

// Update runs fn in one write transaction.
func (s *Store) Update(ctx context.Context, fn func(tx *Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sqlTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(&Tx{ctx: ctx, tx: sqlTx}); err != nil {
		_ = sqlTx.Rollback()
		return err
	}
	if err := sqlTx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMS(v int64) time.Time { return time.UnixMilli(v).UTC() }

func fromNullMS(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return fromMS(v.Int64)
}

// ObjectRef identifies a stored object.
type ObjectRef struct {
	GVR       schema.GroupVersionResource
	Kind      string
	Namespace string
	Name      string
	UID       string
}

// UpsertObject stores the latest version of an object. hash identifies the
// content which matters: if it equals the stored hash nothing is written and
// changed is false. If keepRevision is true, a compressed copy is added to the
// revisions table.
func (tx *Tx) UpsertObject(ref ObjectRef, resourceVersion, hash string, object []byte, keepRevision bool, now time.Time) (changed bool, err error) {
	var oldHash string
	var deletedAt sql.NullInt64
	err = tx.tx.QueryRowContext(tx.ctx, "SELECT hash, deleted_at FROM objects WHERE uid = ?", ref.UID).Scan(&oldHash, &deletedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return false, fmt.Errorf("read object %s: %w", ref.UID, err)
	case oldHash == hash && !deletedAt.Valid:
		return false, nil
	}
	_, err = tx.tx.ExecContext(tx.ctx, `
		INSERT INTO objects (uid, api_group, api_version, resource, kind, namespace, name, resource_version, hash, object, first_seen, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (uid) DO UPDATE SET
			api_version = excluded.api_version, kind = excluded.kind,
			resource_version = excluded.resource_version, hash = excluded.hash,
			object = excluded.object, updated_at = excluded.updated_at, deleted_at = NULL`,
		ref.UID, ref.GVR.Group, ref.GVR.Version, ref.GVR.Resource, ref.Kind, ref.Namespace, ref.Name,
		resourceVersion, hash, string(object), ms(now), ms(now))
	if err != nil {
		return false, fmt.Errorf("write object %s: %w", ref.UID, err)
	}
	if keepRevision {
		gz, err := gzipBytes(object)
		if err != nil {
			return false, err
		}
		if _, err := tx.tx.ExecContext(tx.ctx,
			"INSERT INTO revisions (uid, resource_version, observed_at, object_gz) VALUES (?, ?, ?, ?)",
			ref.UID, resourceVersion, ms(now), gz); err != nil {
			return false, fmt.Errorf("write revision %s: %w", ref.UID, err)
		}
	}
	return true, nil
}

// MarkDeleted records that an object is gone. Its current conditions are
// dropped; the history is kept.
func (tx *Tx) MarkDeleted(uid string, now time.Time) error {
	if _, err := tx.tx.ExecContext(tx.ctx,
		"UPDATE objects SET deleted_at = ? WHERE uid = ? AND deleted_at IS NULL", ms(now), uid); err != nil {
		return fmt.Errorf("mark %s deleted: %w", uid, err)
	}
	if _, err := tx.tx.ExecContext(tx.ctx, "DELETE FROM conditions WHERE uid = ?", uid); err != nil {
		return fmt.Errorf("drop conditions of %s: %w", uid, err)
	}
	return nil
}

// MarkMissingDeleted marks all stored objects of a resource type as deleted
// which are not in live. Used after the initial list of a watch, to catch
// deletions which happened while konmon was not running.
func (tx *Tx) MarkMissingDeleted(gr schema.GroupResource, live map[string]struct{}, now time.Time) (int, error) {
	stored, err := tx.existingUIDs(gr)
	if err != nil {
		return 0, err
	}
	var missing []string
	for _, uid := range stored {
		if _, ok := live[uid]; !ok {
			missing = append(missing, uid)
		}
	}
	for _, uid := range missing {
		if err := tx.MarkDeleted(uid, now); err != nil {
			return 0, err
		}
	}
	return len(missing), nil
}

func (tx *Tx) existingUIDs(gr schema.GroupResource) ([]string, error) {
	rows, err := tx.tx.QueryContext(tx.ctx,
		"SELECT uid FROM objects WHERE api_group = ? AND resource = ? AND deleted_at IS NULL", gr.Group, gr.Resource)
	if err != nil {
		return nil, fmt.Errorf("list objects of %s: %w", gr, err)
	}
	defer func() { _ = rows.Close() }()
	var uids []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		uids = append(uids, uid)
	}
	return uids, rows.Err()
}

// Condition is one entry of status.conditions.
type Condition struct {
	Type               string
	Status             string
	Reason             string
	Message            string
	LastTransitionTime string
}

// UpdateConditions replaces the current conditions of an object and adds a
// history row for every condition which is new, changed or removed. A change
// of only lastTransitionTime is stored but not recorded as history.
func (tx *Tx) UpdateConditions(uid string, conditions []Condition, now time.Time) (historyRows int, err error) {
	old, err := tx.currentConditions(uid)
	if err != nil {
		return 0, err
	}
	seen := map[string]struct{}{}
	for _, c := range conditions {
		if _, dup := seen[c.Type]; dup {
			continue
		}
		seen[c.Type] = struct{}{}
		prev, existed := old[c.Type]
		if existed && prev == c {
			continue
		}
		if !existed || prev.Status != c.Status || prev.Reason != c.Reason || prev.Message != c.Message {
			if err := tx.addHistory(uid, "set", c, now); err != nil {
				return 0, err
			}
			historyRows++
		}
		if _, err := tx.tx.ExecContext(tx.ctx, `
			INSERT INTO conditions (uid, type, status, reason, message, last_transition_time) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (uid, type) DO UPDATE SET status = excluded.status, reason = excluded.reason,
				message = excluded.message, last_transition_time = excluded.last_transition_time`,
			uid, c.Type, c.Status, c.Reason, c.Message, c.LastTransitionTime); err != nil {
			return 0, fmt.Errorf("write condition %s of %s: %w", c.Type, uid, err)
		}
	}
	for t, c := range old {
		if _, ok := seen[t]; ok {
			continue
		}
		if err := tx.addHistory(uid, "removed", c, now); err != nil {
			return 0, err
		}
		historyRows++
		if _, err := tx.tx.ExecContext(tx.ctx, "DELETE FROM conditions WHERE uid = ? AND type = ?", uid, t); err != nil {
			return 0, fmt.Errorf("delete condition %s of %s: %w", t, uid, err)
		}
	}
	return historyRows, nil
}

func (tx *Tx) currentConditions(uid string) (map[string]Condition, error) {
	rows, err := tx.tx.QueryContext(tx.ctx,
		"SELECT type, status, reason, message, last_transition_time FROM conditions WHERE uid = ?", uid)
	if err != nil {
		return nil, fmt.Errorf("read conditions of %s: %w", uid, err)
	}
	defer func() { _ = rows.Close() }()
	result := map[string]Condition{}
	for rows.Next() {
		var c Condition
		if err := rows.Scan(&c.Type, &c.Status, &c.Reason, &c.Message, &c.LastTransitionTime); err != nil {
			return nil, err
		}
		result[c.Type] = c
	}
	return result, rows.Err()
}

func (tx *Tx) addHistory(uid, change string, c Condition, now time.Time) error {
	_, err := tx.tx.ExecContext(tx.ctx, `
		INSERT INTO condition_history (uid, observed_at, change, type, status, reason, message, last_transition_time)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		uid, ms(now), change, c.Type, c.Status, c.Reason, c.Message, c.LastTransitionTime)
	if err != nil {
		return fmt.Errorf("write condition history of %s: %w", uid, err)
	}
	return nil
}

// FindingRow is one period in which a finding was open.
type FindingRow struct {
	ID         int64
	Key        string
	Finding    checks.Finding
	FirstSeen  time.Time
	LastSeen   time.Time
	ResolvedAt time.Time // zero while open
}

// SyncFindings makes the open findings equal to current: new findings are
// opened, known ones are updated, and open findings which are not in current
// are resolved, unless keep returns true for them (keep may be nil). It
// returns the findings which are open afterwards and those resolved by this
// call.
func (tx *Tx) SyncFindings(current []checks.Finding, keep func(*FindingRow) bool, now time.Time) (open, resolved []FindingRow, err error) {
	active, err := tx.openFindings()
	if err != nil {
		return nil, nil, err
	}
	byKey := make(map[string]FindingRow, len(active))
	for _, r := range active {
		byKey[r.Key] = r
	}
	seen := make(map[string]struct{}, len(current))
	for i := range current {
		f := current[i]
		key := f.ID()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		data, err := json.Marshal(f)
		if err != nil {
			return nil, nil, fmt.Errorf("encode finding %s: %w", key, err)
		}
		if r, ok := byKey[key]; ok {
			if _, err := tx.tx.ExecContext(tx.ctx,
				"UPDATE findings SET finding = ?, last_seen = ? WHERE id = ?", string(data), ms(now), r.ID); err != nil {
				return nil, nil, fmt.Errorf("update finding %s: %w", key, err)
			}
			r.Finding, r.LastSeen = f, now
			open = append(open, r)
			continue
		}
		res, err := tx.tx.ExecContext(tx.ctx,
			"INSERT INTO findings (key, uid, check_name, finding, first_seen, last_seen) VALUES (?, ?, ?, ?, ?, ?)",
			key, f.UID, f.Check, string(data), ms(now), ms(now))
		if err != nil {
			return nil, nil, fmt.Errorf("insert finding %s: %w", key, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return nil, nil, err
		}
		open = append(open, FindingRow{ID: id, Key: key, Finding: f, FirstSeen: now, LastSeen: now})
	}
	for _, r := range active {
		if _, ok := seen[r.Key]; ok {
			continue
		}
		if keep != nil && keep(&r) {
			// The check failed for this object (or its objects are not
			// known): it did not say the finding is gone. It is still
			// believed open, so last_seen moves on.
			if _, err := tx.tx.ExecContext(tx.ctx,
				"UPDATE findings SET last_seen = ? WHERE id = ?", ms(now), r.ID); err != nil {
				return nil, nil, fmt.Errorf("update finding %s: %w", r.Key, err)
			}
			r.LastSeen = now
			open = append(open, r)
			continue
		}
		if _, err := tx.tx.ExecContext(tx.ctx,
			"UPDATE findings SET resolved_at = ? WHERE id = ?", ms(now), r.ID); err != nil {
			return nil, nil, fmt.Errorf("resolve finding %s: %w", r.Key, err)
		}
		r.ResolvedAt = now
		resolved = append(resolved, r)
	}
	return open, resolved, nil
}

func (tx *Tx) openFindings() ([]FindingRow, error) {
	rows, err := tx.tx.QueryContext(tx.ctx, findingSelect+" WHERE resolved_at IS NULL")
	if err != nil {
		return nil, fmt.Errorf("read open findings: %w", err)
	}
	return scanFindings(rows)
}

const findingSelect = "SELECT id, key, finding, first_seen, last_seen, resolved_at FROM findings"

func scanFindings(rows *sql.Rows) ([]FindingRow, error) {
	defer func() { _ = rows.Close() }()
	var result []FindingRow
	for rows.Next() {
		var r FindingRow
		var data string
		var first, last int64
		var resolved sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Key, &data, &first, &last, &resolved); err != nil {
			return nil, err
		}
		if err := decodeFinding(data, &r.Finding); err != nil {
			return nil, fmt.Errorf("decode finding %d: %w", r.ID, err)
		}
		r.FirstSeen, r.LastSeen, r.ResolvedAt = fromMS(first), fromMS(last), fromNullMS(resolved)
		result = append(result, r)
	}
	return result, rows.Err()
}

// Prune deletes history older than before: revisions, condition history,
// resolved findings, objects deleted before that time, and usage buckets.
func (tx *Tx) Prune(before time.Time) (int64, error) {
	var total int64
	for _, q := range []string{
		"DELETE FROM revisions WHERE observed_at < ?",
		"DELETE FROM condition_history WHERE observed_at < ?",
		"DELETE FROM findings WHERE resolved_at IS NOT NULL AND resolved_at < ?",
		"DELETE FROM revisions WHERE uid IN (SELECT uid FROM objects WHERE deleted_at < ?)",
		"DELETE FROM objects WHERE deleted_at < ?",
		"DELETE FROM usage WHERE bucket < ?",
		"DELETE FROM volume_usage WHERE bucket < ?",
		"DELETE FROM node_boots WHERE first_seen < ?",
		"DELETE FROM crash_logs WHERE fetched_at < ?",
		pruneSecretDataSQL,
	} {
		res, err := tx.tx.ExecContext(tx.ctx, q, ms(before))
		if err != nil {
			return total, fmt.Errorf("prune: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// FindingsAt returns the findings which were open at time t, ordered by
// first_seen.
func (s *Store) FindingsAt(ctx context.Context, t time.Time) ([]FindingRow, error) {
	rows, err := s.db.QueryContext(ctx, findingSelect+
		" WHERE first_seen <= ? AND (resolved_at IS NULL OR resolved_at > ?) ORDER BY first_seen, id", ms(t), ms(t))
	if err != nil {
		return nil, fmt.Errorf("read findings: %w", err)
	}
	return scanFindings(rows)
}

// ResolvedSince returns findings resolved at or after t: with
// --resend-resolved 0, a finding resolved now is still sent once.
func (s *Store) ResolvedSince(ctx context.Context, t time.Time) ([]FindingRow, error) {
	rows, err := s.db.QueryContext(ctx, findingSelect+" WHERE resolved_at >= ? ORDER BY resolved_at, id", ms(t))
	if err != nil {
		return nil, fmt.Errorf("read resolved findings: %w", err)
	}
	return scanFindings(rows)
}

// FindingsOfObject returns all findings of one object which were open after
// since.
func (s *Store) FindingsOfObject(ctx context.Context, uid string, since time.Time) ([]FindingRow, error) {
	rows, err := s.db.QueryContext(ctx, findingSelect+
		" WHERE uid = ? AND (resolved_at IS NULL OR resolved_at >= ?) ORDER BY first_seen, id", uid, ms(since))
	if err != nil {
		return nil, fmt.Errorf("read findings of %s: %w", uid, err)
	}
	return scanFindings(rows)
}

// ObjectRow is a stored object without its content.
type ObjectRow struct {
	ObjectRef
	FirstSeen time.Time
	UpdatedAt time.Time
	DeletedAt time.Time // zero if the object exists
}

// FindObjects returns the objects with this name. resource matches the plural
// resource name or the kind (case-insensitive); group is optional. An empty
// namespace matches all namespaces.
func (s *Store) FindObjects(ctx context.Context, resource, group, namespace, name string) ([]ObjectRow, error) {
	q := `SELECT uid, api_group, api_version, resource, kind, namespace, name, first_seen, updated_at, deleted_at
		FROM objects WHERE (resource = ? OR lower(kind) = ?) AND name = ?`
	args := []any{strings.ToLower(resource), strings.ToLower(resource), name}
	if group != "" {
		q += " AND api_group = ?"
		args = append(args, group)
	}
	if namespace != "" {
		q += " AND namespace = ?"
		args = append(args, namespace)
	}
	rows, err := s.db.QueryContext(ctx, q+" ORDER BY first_seen", args...)
	if err != nil {
		return nil, fmt.Errorf("find objects: %w", err)
	}
	return scanObjectRows(rows)
}

// ConditionHistorySince returns the condition changes of all objects after
// since, by UID.
func (s *Store) ConditionHistorySince(ctx context.Context, since time.Time) (map[string][]HistoryRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT uid, observed_at, change, type, status, reason, message, last_transition_time
		FROM condition_history WHERE observed_at >= ? ORDER BY observed_at, id`, ms(since))
	if err != nil {
		return nil, fmt.Errorf("read condition history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := map[string][]HistoryRow{}
	for rows.Next() {
		var r HistoryRow
		var uid string
		var observed int64
		if err := rows.Scan(&uid, &observed, &r.Change, &r.Type, &r.Status, &r.Reason, &r.Message, &r.LastTransitionTime); err != nil {
			return nil, err
		}
		r.ObservedAt = fromMS(observed)
		result[uid] = append(result[uid], r)
	}
	return result, rows.Err()
}

// Objects calls fn for every object which is not deleted, with its JSON.
func (s *Store) Objects(ctx context.Context, fn func(ref ObjectRef, object []byte) error) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT uid, api_group, api_version, resource, kind, namespace, name, object
		FROM objects WHERE deleted_at IS NULL ORDER BY api_group, resource, namespace, name`)
	if err != nil {
		return fmt.Errorf("read objects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r ObjectRef
		var data []byte
		if err := rows.Scan(&r.UID, &r.GVR.Group, &r.GVR.Version, &r.GVR.Resource, &r.Kind, &r.Namespace, &r.Name, &data); err != nil {
			return err
		}
		if err := fn(r, data); err != nil {
			return err
		}
	}
	return rows.Err()
}

// HistoryRow is one recorded condition change.
type HistoryRow struct {
	ObservedAt time.Time
	Change     string
	Condition
}

// ConditionHistory returns the condition changes of one object after since.
// CurrentConditions returns the conditions an object has now (the
// conditions table: not pruned like the history).
func (s *Store) CurrentConditions(ctx context.Context, uid string) ([]Condition, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT type, status, reason, message, last_transition_time
		FROM conditions WHERE uid = ? ORDER BY type`, uid)
	if err != nil {
		return nil, fmt.Errorf("read conditions of %s: %w", uid, err)
	}
	defer func() { _ = rows.Close() }()
	var result []Condition
	for rows.Next() {
		var c Condition
		if err := rows.Scan(&c.Type, &c.Status, &c.Reason, &c.Message, &c.LastTransitionTime); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

func (s *Store) ConditionHistory(ctx context.Context, uid string, since time.Time) ([]HistoryRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT observed_at, change, type, status, reason, message, last_transition_time
		FROM condition_history WHERE uid = ? AND observed_at >= ? ORDER BY observed_at, id`, uid, ms(since))
	if err != nil {
		return nil, fmt.Errorf("read condition history of %s: %w", uid, err)
	}
	defer func() { _ = rows.Close() }()
	var result []HistoryRow
	for rows.Next() {
		var r HistoryRow
		var observed int64
		if err := rows.Scan(&observed, &r.Change, &r.Type, &r.Status, &r.Reason, &r.Message, &r.LastTransitionTime); err != nil {
			return nil, err
		}
		r.ObservedAt = fromMS(observed)
		result = append(result, r)
	}
	return result, rows.Err()
}

// Revision is one stored version of an object.
type Revision struct {
	ResourceVersion string
	ObservedAt      time.Time
	Object          []byte
}

// Revisions returns the stored revisions of one object after since.
func (s *Store) Revisions(ctx context.Context, uid string, since time.Time) ([]Revision, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT resource_version, observed_at, object_gz FROM revisions
		WHERE uid = ? AND observed_at >= ? ORDER BY observed_at, rowid`, uid, ms(since))
	if err != nil {
		return nil, fmt.Errorf("read revisions of %s: %w", uid, err)
	}
	return scanRevisions(rows, uid)
}

// LatestRevisions returns the newest limit revisions of one object with
// their content, newest first.
func (s *Store) LatestRevisions(ctx context.Context, uid string, limit int) ([]Revision, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT resource_version, observed_at, object_gz FROM revisions
		WHERE uid = ? ORDER BY observed_at DESC, rowid DESC LIMIT ?`, uid, limit)
	if err != nil {
		return nil, fmt.Errorf("read revisions of %s: %w", uid, err)
	}
	return scanRevisions(rows, uid)
}

func scanRevisions(rows *sql.Rows, uid string) ([]Revision, error) {
	defer func() { _ = rows.Close() }()
	var result []Revision
	for rows.Next() {
		var r Revision
		var observed int64
		var gz []byte
		if err := rows.Scan(&r.ResourceVersion, &observed, &gz); err != nil {
			return nil, err
		}
		r.ObservedAt = fromMS(observed)
		var err error
		if r.Object, err = gunzipBytes(gz); err != nil {
			return nil, fmt.Errorf("decompress revision %s of %s: %w", r.ResourceVersion, uid, err)
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzipBytes(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	return io.ReadAll(r)
}

// AddUsage adds samples to their usage buckets (bucket start in ms).
func (tx *Tx) AddUsage(bucket time.Time, samples []usage.Sample) error {
	for _, smp := range samples {
		if _, err := tx.tx.ExecContext(tx.ctx, `
			INSERT INTO usage (bucket, namespace, kind, workload, container, samples, cpu_sum, cpu_max, mem_max)
			VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?)
			ON CONFLICT (bucket, namespace, kind, workload, container) DO UPDATE SET
				samples = samples + 1,
				cpu_sum = cpu_sum + excluded.cpu_sum,
				cpu_max = max(cpu_max, excluded.cpu_max),
				mem_max = max(mem_max, excluded.mem_max)`,
			ms(bucket), smp.Namespace, smp.Kind, smp.Workload, smp.Container, smp.CPU, smp.CPU, smp.Memory); err != nil {
			return fmt.Errorf("add usage: %w", err)
		}
	}
	return nil
}

// ErrNoUsage: the database is older than the usage table.
var ErrNoUsage = errors.New("this database has no usage data: it is recorded by konmon run since the release which added suggest-requests")

// Usage returns the usage buckets which start at or after since. An empty
// namespace matches all namespaces.
func (s *Store) Usage(ctx context.Context, since time.Time, namespace string) ([]usage.Bucket, error) {
	q := `SELECT bucket, namespace, kind, workload, container, samples, cpu_sum, cpu_max, mem_max
		FROM usage WHERE bucket >= ?`
	args := []any{ms(since)}
	if namespace != "" {
		q += " AND namespace = ?"
		args = append(args, namespace)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, ErrNoUsage
		}
		return nil, fmt.Errorf("read usage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []usage.Bucket
	for rows.Next() {
		var b usage.Bucket
		var bucket int64
		if err := rows.Scan(&bucket, &b.Namespace, &b.Kind, &b.Workload, &b.Container,
			&b.Samples, &b.CPUSum, &b.CPUMax, &b.MemMax); err != nil {
			return nil, err
		}
		b.Start = fromMS(bucket)
		result = append(result, b)
	}
	return result, rows.Err()
}

// VolumeSample is one row of volume_usage.
type VolumeSample struct {
	Namespace, PVC, UID, Node string
	Bucket, At                time.Time
	Stats                     checks.VolumeStats
}

// AddVolumeUsage stores the stats of the volumes as the sample of the hour
// of now: the last one of the hour wins. Stale stats are skipped. uidOf
// returns the UID of a PVC ("" if not known); nil for none.
func (tx *Tx) AddVolumeUsage(now time.Time, stats map[checks.VolumeKey]checks.VolumeStats, uidOf func(checks.VolumeKey) string) error {
	bucket := now.UTC().Truncate(time.Hour)
	for k, v := range stats {
		if v.Stale {
			continue
		}
		at := v.Time
		if at.IsZero() {
			at = now
		}
		uid := ""
		if uidOf != nil {
			uid = uidOf(k)
		}
		if _, err := tx.tx.ExecContext(tx.ctx, `
			INSERT INTO volume_usage (bucket, namespace, pvc, uid, at, node, used_bytes, available_bytes, capacity_bytes, inodes, inodes_used, inodes_free)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (namespace, pvc, bucket) DO UPDATE SET
				uid = excluded.uid, at = excluded.at, node = excluded.node, used_bytes = excluded.used_bytes,
				available_bytes = excluded.available_bytes, capacity_bytes = excluded.capacity_bytes,
				inodes = excluded.inodes, inodes_used = excluded.inodes_used, inodes_free = excluded.inodes_free`,
			ms(bucket), k.Namespace, k.PVC, uid, ms(at), v.Node, nullUint(v.UsedBytes), nullUint(v.AvailableBytes), nullUint(v.CapacityBytes),
			nullUint(v.Inodes), nullUint(v.InodesUsed), nullUint(v.InodesFree)); err != nil {
			return fmt.Errorf("add volume usage: %w", err)
		}
	}
	return nil
}

func nullUint(v *uint64) any {
	if v == nil {
		return nil
	}
	return int64(*v) //nolint:gosec // bytes and inodes fit into int64
}

// VolumeUsage returns the samples of the volumes since then, oldest first.
// A database without the table (written by an older konmon) has none.
func (s *Store) VolumeUsage(ctx context.Context, since time.Time) ([]VolumeSample, error) {
	return s.volumeUsage(ctx, "bucket >= ?", ms(since))
}

// VolumeUsageOf is VolumeUsage of one PVC (by its primary key).
func (s *Store) VolumeUsageOf(ctx context.Context, namespace, pvc string, since time.Time) ([]VolumeSample, error) {
	return s.volumeUsage(ctx, "namespace = ? AND pvc = ? AND bucket >= ?", namespace, pvc, ms(since))
}

func (s *Store) volumeUsage(ctx context.Context, cond string, args ...any) ([]VolumeSample, error) {
	//nolint:gosec // cond is a constant of the callers, the values are bound
	rows, err := s.db.QueryContext(ctx, `SELECT bucket, namespace, pvc, uid, at, node, used_bytes, available_bytes, capacity_bytes,
		inodes, inodes_used, inodes_free FROM volume_usage WHERE `+cond+` ORDER BY bucket`, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, fmt.Errorf("read volume usage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []VolumeSample
	for rows.Next() {
		var smp VolumeSample
		var bucket, at int64
		var vals [6]sql.NullInt64
		if err := rows.Scan(&bucket, &smp.Namespace, &smp.PVC, &smp.UID, &at, &smp.Node,
			&vals[0], &vals[1], &vals[2], &vals[3], &vals[4], &vals[5]); err != nil {
			return nil, err
		}
		u := func(v sql.NullInt64) *uint64 {
			if !v.Valid || v.Int64 < 0 {
				return nil
			}
			x := uint64(v.Int64)
			return &x
		}
		smp.Bucket, smp.At = fromMS(bucket), fromMS(at)
		smp.Stats = checks.VolumeStats{
			Node: smp.Node, Time: smp.At, UsedBytes: u(vals[0]), AvailableBytes: u(vals[1]), CapacityBytes: u(vals[2]),
			Inodes: u(vals[3]), InodesUsed: u(vals[4]), InodesFree: u(vals[5]),
		}
		result = append(result, smp)
	}
	return result, rows.Err()
}

// NewestVolumeSample returns the time of the newest volume sample; zero if
// there is none (or no table).
func (s *Store) NewestVolumeSample(ctx context.Context) (time.Time, error) {
	var at sql.NullInt64
	err := s.db.QueryRowContext(ctx, "SELECT max(at) FROM volume_usage").Scan(&at)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return time.Time{}, nil
		}
		return time.Time{}, fmt.Errorf("read volume usage: %w", err)
	}
	if !at.Valid {
		return time.Time{}, nil
	}
	return fromMS(at.Int64), nil
}

// ObjectJSON returns the stored JSON of the live object, or nil.
func (s *Store) ObjectJSON(ctx context.Context, gr schema.GroupResource, namespace, name string) ([]byte, error) {
	_, data, err := s.LiveObject(ctx, gr, namespace, name)
	return data, err
}

// decodeFinding decodes a stored finding. A finding stored before konmon
// 0.1 may be of category hygiene: it is info now, so it does not alert
// before the next evaluation stores it again.
func decodeFinding(data string, f *checks.Finding) error {
	if err := json.Unmarshal([]byte(data), f); err != nil {
		return err
	}
	var legacy struct {
		Category string `json:"category"`
	}
	if err := json.Unmarshal([]byte(data), &legacy); err != nil {
		return err
	}
	if legacy.Category == "hygiene" {
		f.Severity = checks.SeverityInfo
	}
	return nil
}

// NodeBoot is a boot of a Node: a boot ID, when konmon saw it first, and
// whether it was a reboot (not the first boot konmon saw of the Node).
type NodeBoot struct {
	NodeUID, Node, BootID string
	FirstSeen             time.Time
	Reboot                bool
}

// AddNodeBoots records boot IDs which are new (seen at now).
func (tx *Tx) AddNodeBoots(now time.Time, boots []NodeBoot) error {
	for _, b := range boots {
		if _, err := tx.tx.ExecContext(tx.ctx, `
			INSERT INTO node_boots (node_uid, node, boot_id, first_seen, reboot) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (node_uid, boot_id) DO NOTHING`,
			b.NodeUID, b.Node, b.BootID, ms(now), b.Reboot); err != nil {
			return fmt.Errorf("add node boot: %w", err)
		}
	}
	return nil
}

// NodeBoots returns all recorded boots, by Node uid, oldest first. A
// database without the table (an older konmon) has none.
func (s *Store) NodeBoots(ctx context.Context) (map[string][]NodeBoot, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT node_uid, node, boot_id, first_seen, reboot FROM node_boots ORDER BY first_seen, boot_id`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return map[string][]NodeBoot{}, nil
		}
		return nil, fmt.Errorf("read node boots: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := map[string][]NodeBoot{}
	for rows.Next() {
		var b NodeBoot
		var first int64
		if err := rows.Scan(&b.NodeUID, &b.Node, &b.BootID, &first, &b.Reboot); err != nil {
			return nil, err
		}
		b.FirstSeen = fromMS(first)
		result[b.NodeUID] = append(result[b.NodeUID], b)
	}
	return result, rows.Err()
}

// FindingsSince returns the findings which are open, or were open at or
// after since (resolved since then), ordered by first_seen.
// FindingsOpenedSince returns the findings first seen at or after since,
// open or resolved.
func (s *Store) FindingsOpenedSince(ctx context.Context, since time.Time) ([]FindingRow, error) {
	rows, err := s.db.QueryContext(ctx, findingSelect+" WHERE first_seen >= ? ORDER BY first_seen, id", ms(since))
	if err != nil {
		return nil, fmt.Errorf("read findings: %w", err)
	}
	return scanFindings(rows)
}

func (s *Store) FindingsSince(ctx context.Context, since time.Time) ([]FindingRow, error) {
	rows, err := s.db.QueryContext(ctx, findingSelect+
		" WHERE resolved_at IS NULL OR resolved_at >= ? ORDER BY first_seen, id", ms(since))
	if err != nil {
		return nil, fmt.Errorf("read findings: %w", err)
	}
	return scanFindings(rows)
}

// Oldest returns when konmon first saw an object: the start of the data
// (zero for an empty database).
func (s *Store) Oldest(ctx context.Context) (time.Time, error) {
	var v sql.NullInt64
	if err := s.db.QueryRowContext(ctx, "SELECT min(first_seen) FROM objects").Scan(&v); err != nil {
		return time.Time{}, fmt.Errorf("read the oldest object: %w", err)
	}
	return fromNullMS(v), nil
}

// ObjectQuery selects stored objects, see ListObjects. Empty fields match
// everything.
type ObjectQuery struct {
	Group, Resource, Namespace string
	// Search: each word is a substring of the name, namespace or kind
	// (case-insensitive).
	Search string
	// Deleted also returns deleted objects.
	Deleted bool
	// Labels: only objects whose labels match; nil: all.
	Labels labels.Selector
	// Contains: only objects whose stored JSON contains the text (case
	// sensitive): a name, an image, an IP. It reads the JSON of every
	// candidate.
	Contains string
	// Sort is one of name, namespace, resource, first_seen, updated_at,
	// deleted_at, or match (with Search: the name equal to its last word
	// first, then names starting with it, then short names); "" sorts by
	// resource, namespace and name.
	Sort string
	Desc bool
	// Limit is the maximum number of rows; 0 means 1000.
	Limit int
}

// MaxObjectCount caps the count of ListObjects: counting more would scan
// the whole table for each keystroke of a search.
const MaxObjectCount = 100000

var objectSorts = map[string]string{
	"name":       "name",
	"namespace":  "namespace",
	"resource":   "resource",
	"first_seen": "first_seen",
	"updated_at": "updated_at",
	"deleted_at": "deleted_at",
}

// ListObjects returns the stored objects without content, and the number
// of matching objects (which may be more than the rows returned; at most
// MaxObjectCount+1).
func (s *Store) ListObjects(ctx context.Context, q ObjectQuery) ([]ObjectRow, int, error) {
	where := []string{"1=1"}
	var args []any
	if q.Group != "" || q.Resource != "" {
		where = append(where, "api_group = ? AND resource = ?")
		args = append(args, q.Group, q.Resource)
	}
	if q.Namespace != "" {
		where = append(where, "namespace = ?")
		args = append(args, q.Namespace)
	}
	for _, word := range strings.Fields(strings.ToLower(q.Search)) {
		where = append(where, `(instr(lower(name), ?) > 0 OR instr(lower(namespace), ?) > 0 OR instr(lower(kind), ?) > 0)`)
		args = append(args, word, word, word)
	}
	if !q.Deleted {
		where = append(where, "deleted_at IS NULL")
	}
	if q.Contains != "" {
		// The JSON is stored as json.Marshal writes it: <, >, &, " and \
		// are escaped there.
		escaped, err := json.Marshal(q.Contains)
		if err != nil {
			return nil, 0, fmt.Errorf("contains: %w", err)
		}
		where = append(where, "(instr(object, ?) > 0 OR instr(object, ?) > 0)")
		args = append(args, q.Contains, string(escaped[1:len(escaped)-1]))
	}
	cond := strings.Join(where, " AND ")
	if q.Labels != nil && !q.Labels.Empty() {
		return s.listObjectsByLabels(ctx, q, cond, args)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM objects WHERE "+cond+" LIMIT ?)",
		append(slices.Clone(args), MaxObjectCount+1)...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count objects: %w", err)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 1000
	}
	order := "api_group, resource, namespace, name"
	if col, ok := objectSorts[q.Sort]; ok {
		dir := "ASC"
		if q.Desc {
			dir = "DESC"
		}
		order = col + " " + dir + ", namespace, name, uid"
	}
	var orderArgs []any
	if words := strings.Fields(strings.ToLower(q.Search)); q.Sort == "match" && len(words) > 0 {
		last := words[len(words)-1]
		order = "lower(name) = ? DESC, instr(lower(name), ?) = 1 DESC, length(name), name, namespace, uid"
		orderArgs = []any{last, last}
	}
	args = append(args, orderArgs...)
	//nolint:gosec // cond and order are made of constant fragments, the values are bound
	rows, err := s.db.QueryContext(ctx, `SELECT uid, api_group, api_version, resource, kind, namespace, name, first_seen, updated_at, deleted_at
		FROM objects WHERE `+cond+` ORDER BY `+order+` LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list objects: %w", err)
	}
	result, err := scanObjectRows(rows)
	return result, total, err
}

// listObjectsByLabels is ListObjects with a label selector: it reads the
// labels of every candidate and filters them here.
func (s *Store) listObjectsByLabels(ctx context.Context, q ObjectQuery, cond string, args []any) ([]ObjectRow, int, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 1000
	}
	order := "api_group, resource, namespace, name"
	if col, ok := objectSorts[q.Sort]; ok {
		dir := "ASC"
		if q.Desc {
			dir = "DESC"
		}
		order = col + " " + dir + ", namespace, name, uid"
	}
	//nolint:gosec // cond and order are made of constant fragments, the values are bound
	rows, err := s.db.QueryContext(ctx, `SELECT uid, api_group, api_version, resource, kind, namespace, name, first_seen, updated_at, deleted_at,
		coalesce(json_extract(object, '$.metadata.labels'), '{}')
		FROM objects WHERE `+cond+` ORDER BY `+order, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list objects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []ObjectRow
	total := 0
	for rows.Next() {
		var r ObjectRow
		var first, updated int64
		var deleted sql.NullInt64
		var rawLabels string
		if err := rows.Scan(&r.UID, &r.GVR.Group, &r.GVR.Version, &r.GVR.Resource, &r.Kind, &r.Namespace, &r.Name,
			&first, &updated, &deleted, &rawLabels); err != nil {
			return nil, 0, err
		}
		var set map[string]string
		if json.Unmarshal([]byte(rawLabels), &set) != nil || !q.Labels.Matches(labels.Set(set)) {
			continue
		}
		total++
		if total > MaxObjectCount {
			break
		}
		if len(result) < limit {
			r.FirstSeen, r.UpdatedAt, r.DeletedAt = fromMS(first), fromMS(updated), fromNullMS(deleted)
			result = append(result, r)
		}
	}
	return result, total, rows.Err()
}

func scanObjectRows(rows *sql.Rows) ([]ObjectRow, error) {
	defer func() { _ = rows.Close() }()
	var result []ObjectRow
	for rows.Next() {
		var r ObjectRow
		var first, updated int64
		var deleted sql.NullInt64
		if err := rows.Scan(&r.UID, &r.GVR.Group, &r.GVR.Version, &r.GVR.Resource, &r.Kind, &r.Namespace, &r.Name,
			&first, &updated, &deleted); err != nil {
			return nil, err
		}
		r.FirstSeen, r.UpdatedAt, r.DeletedAt = fromMS(first), fromMS(updated), fromNullMS(deleted)
		result = append(result, r)
	}
	return result, rows.Err()
}

// ObjectByUID returns a stored object with its JSON; sql.ErrNoRows if there
// is none.
func (s *Store) ObjectByUID(ctx context.Context, uid string) (ObjectRow, []byte, error) {
	row := s.db.QueryRowContext(ctx, `SELECT uid, api_group, api_version, resource, kind, namespace, name, first_seen, updated_at, deleted_at, object
		FROM objects WHERE uid = ?`, uid)
	var r ObjectRow
	var first, updated int64
	var deleted sql.NullInt64
	var data []byte
	if err := row.Scan(&r.UID, &r.GVR.Group, &r.GVR.Version, &r.GVR.Resource, &r.Kind, &r.Namespace, &r.Name,
		&first, &updated, &deleted, &data); err != nil {
		return ObjectRow{}, nil, err
	}
	r.FirstSeen, r.UpdatedAt, r.DeletedAt = fromMS(first), fromMS(updated), fromNullMS(deleted)
	return r, data, nil
}

// ResourceCount is the number of stored objects of a type.
type ResourceCount struct {
	Group, Resource, Kind string
	Objects, Deleted      int
}

// ResourceCounts returns the number of objects and deleted objects of each
// stored type, ordered by group and resource.
func (s *Store) ResourceCounts(ctx context.Context) ([]ResourceCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT api_group, resource, max(kind),
		sum(deleted_at IS NULL), sum(deleted_at IS NOT NULL)
		FROM objects GROUP BY api_group, resource ORDER BY api_group, resource`)
	if err != nil {
		return nil, fmt.Errorf("count objects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []ResourceCount
	for rows.Next() {
		var c ResourceCount
		if err := rows.Scan(&c.Group, &c.Resource, &c.Kind, &c.Objects, &c.Deleted); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

// RevisionTimes returns the resource versions and times of the newest
// limit stored revisions of an object, newest first, without their content,
// and the number of all its revisions.
func (s *Store) RevisionTimes(ctx context.Context, uid string, limit int) ([]Revision, int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM revisions WHERE uid = ?", uid).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count revisions of %s: %w", uid, err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT resource_version, observed_at FROM revisions
		WHERE uid = ? ORDER BY observed_at DESC, rowid DESC LIMIT ?`, uid, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("read revisions of %s: %w", uid, err)
	}
	defer func() { _ = rows.Close() }()
	var result []Revision
	for rows.Next() {
		var r Revision
		var observed int64
		if err := rows.Scan(&r.ResourceVersion, &observed); err != nil {
			return nil, 0, err
		}
		r.ObservedAt = fromMS(observed)
		result = append(result, r)
	}
	return result, total, rows.Err()
}

// RevisionWithPrevious returns the stored revision of an object with the
// resource version, and the one stored before it (nil for the first).
// sql.ErrNoRows if there is no such revision.
func (s *Store) RevisionWithPrevious(ctx context.Context, uid, resourceVersion string) (*Revision, *Revision, error) {
	rowid, err := s.RevisionRowID(ctx, uid, resourceVersion)
	if err != nil {
		return nil, nil, err
	}
	return s.RevisionPair(ctx, uid, rowid)
}

// RevisionAt returns the revision of an object with the rowid;
// sql.ErrNoRows if there is none.
func (s *Store) RevisionAt(ctx context.Context, uid string, rowid int64) (*Revision, error) {
	var r Revision
	var observed int64
	var gz []byte
	err := s.db.QueryRowContext(ctx, `SELECT resource_version, observed_at, object_gz FROM revisions
		WHERE uid = ? AND rowid = ?`, uid, rowid).Scan(&r.ResourceVersion, &observed, &gz)
	if err != nil {
		return nil, err
	}
	r.ObservedAt = fromMS(observed)
	if r.Object, err = gunzipBytes(gz); err != nil {
		return nil, fmt.Errorf("decompress revision %s of %s: %w", r.ResourceVersion, uid, err)
	}
	return &r, nil
}

// PreviousRevision returns the revision of an object stored before the
// one at cursor, with its rowid; nil if there is none.
func (s *Store) PreviousRevision(ctx context.Context, uid string, c Cursor) (*Revision, int64, error) {
	var r Revision
	var observed, rowid int64
	var gz []byte
	err := s.db.QueryRowContext(ctx, `SELECT rowid, resource_version, observed_at, object_gz FROM revisions
		WHERE uid = ? AND observed_at <= ? AND NOT (observed_at = ? AND rowid >= ?)
		ORDER BY observed_at DESC, rowid DESC LIMIT 1`, uid, ms(c.At), ms(c.At), c.RowID).Scan(&rowid, &r.ResourceVersion, &observed, &gz)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read revision before %d of %s: %w", c.RowID, uid, err)
	}
	r.ObservedAt = fromMS(observed)
	if r.Object, err = gunzipBytes(gz); err != nil {
		return nil, 0, fmt.Errorf("decompress revision %s of %s: %w", r.ResourceVersion, uid, err)
	}
	return &r, rowid, nil
}

// RevisionPair returns the revision of an object with the rowid (see
// Change.Cursor), and the one stored before it (nil for the first).
// sql.ErrNoRows if there is no such revision.
func (s *Store) RevisionPair(ctx context.Context, uid string, rowid int64) (*Revision, *Revision, error) {
	var cur Revision
	var observed int64
	var gz []byte
	err := s.db.QueryRowContext(ctx, `SELECT resource_version, observed_at, object_gz FROM revisions
		WHERE uid = ? AND rowid = ?`, uid, rowid).Scan(&cur.ResourceVersion, &observed, &gz)
	if err != nil {
		return nil, nil, err
	}
	cur.ObservedAt = fromMS(observed)
	if cur.Object, err = gunzipBytes(gz); err != nil {
		return nil, nil, fmt.Errorf("decompress revision %s of %s: %w", cur.ResourceVersion, uid, err)
	}
	var prev Revision
	err = s.db.QueryRowContext(ctx, `SELECT resource_version, observed_at, object_gz FROM revisions
		WHERE uid = ? AND observed_at <= ? AND NOT (observed_at = ? AND rowid >= ?)
		ORDER BY observed_at DESC, rowid DESC LIMIT 1`, uid, observed, observed, rowid).Scan(&prev.ResourceVersion, &observed, &gz)
	if errors.Is(err, sql.ErrNoRows) {
		return &cur, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read revision before %s of %s: %w", cur.ResourceVersion, uid, err)
	}
	prev.ObservedAt = fromMS(observed)
	if prev.Object, err = gunzipBytes(gz); err != nil {
		return nil, nil, fmt.Errorf("decompress revision %s of %s: %w", prev.ResourceVersion, uid, err)
	}
	return &cur, &prev, nil
}

// ChangeQuery selects stored revisions, see Changes. Empty fields match
// everything.
type ChangeQuery struct {
	Group, Resource, Namespace string
	// ClusterScoped: with Namespace, also the cluster-scoped objects.
	ClusterScoped bool
	// Search: each word is a substring of the name, namespace or kind.
	Search string
	// Since and Until bound observed_at (Until exclusive; zero: none).
	Since, Until time.Time
	// Before continues a listing: only revisions before this cursor
	// (observed_at, rowid); zero: from the newest.
	Before Cursor
	Limit  int
}

// Cursor is the position of a revision in Changes.
type Cursor struct {
	At    time.Time
	RowID int64
}

// Change is a stored revision with its object.
type Change struct {
	ObjectRow
	ResourceVersion string
	ObservedAt      time.Time
	Cursor          Cursor
	// First: stored when konmon first saw the object (not a change). After
	// pruning, the oldest kept revision of an object is not First.
	First bool
	// objectGz: the revision, compressed; see Object.
	objectGz []byte
}

// Object returns the JSON of the revision.
func (c *Change) Object() ([]byte, error) {
	return gunzipBytes(c.objectGz)
}

// Changes returns stored revisions, newest first, joined with their
// objects.
// changesQuery returns the SQL of Changes.
func changesQuery(q ChangeQuery) (string, []any) {
	where := []string{"r.observed_at >= ?"}
	args := []any{ms(q.Since)}
	if !q.Until.IsZero() {
		where = append(where, "r.observed_at < ?")
		args = append(args, ms(q.Until))
	}
	if !q.Before.At.IsZero() {
		// A range on observed_at, which the index can use (an OR cannot).
		where = append(where, "r.observed_at <= ? AND NOT (r.observed_at = ? AND r.rowid >= ?)")
		args = append(args, ms(q.Before.At), ms(q.Before.At), q.Before.RowID)
	}
	if q.Group != "" || q.Resource != "" {
		where = append(where, "o.api_group = ? AND o.resource = ?")
		args = append(args, q.Group, q.Resource)
	}
	switch {
	case q.Namespace != "" && q.ClusterScoped:
		where = append(where, "o.namespace IN (?, '')")
		args = append(args, q.Namespace)
	case q.Namespace != "":
		where = append(where, "o.namespace = ?")
		args = append(args, q.Namespace)
	}
	for _, word := range strings.Fields(strings.ToLower(q.Search)) {
		where = append(where, `(instr(lower(o.name), ?) > 0 OR instr(lower(o.namespace), ?) > 0 OR instr(lower(o.kind), ?) > 0)`)
		args = append(args, word, word, word)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	return `SELECT r.rowid, r.resource_version, r.observed_at, r.object_gz,
		o.uid, o.api_group, o.api_version, o.resource, o.kind, o.namespace, o.name, o.first_seen, o.updated_at, o.deleted_at,
		r.observed_at <= o.first_seen
		FROM revisions r JOIN objects o ON o.uid = r.uid
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY r.observed_at DESC, r.rowid DESC LIMIT ?`, append(args, limit)
}

func (s *Store) Changes(ctx context.Context, q ChangeQuery) ([]Change, error) {
	query, args := changesQuery(q)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read changes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []Change
	for rows.Next() {
		var c Change
		var observed, first, updated int64
		var deleted sql.NullInt64
		if err := rows.Scan(&c.Cursor.RowID, &c.ResourceVersion, &observed, &c.objectGz,
			&c.UID, &c.GVR.Group, &c.GVR.Version, &c.GVR.Resource, &c.Kind, &c.Namespace, &c.Name, &first, &updated, &deleted,
			&c.First); err != nil {
			return nil, err
		}
		c.ObservedAt = fromMS(observed)
		c.Cursor.At = c.ObservedAt
		c.FirstSeen, c.UpdatedAt, c.DeletedAt = fromMS(first), fromMS(updated), fromNullMS(deleted)
		result = append(result, c)
	}
	return result, rows.Err()
}

// LiveObject returns the object with this name which is not deleted, with
// its JSON; nil if there is none.
func (s *Store) LiveObject(ctx context.Context, gr schema.GroupResource, namespace, name string) (*ObjectRow, []byte, error) {
	row := s.db.QueryRowContext(ctx, `SELECT uid, api_group, api_version, resource, kind, namespace, name, first_seen, updated_at, deleted_at, object
		FROM objects WHERE resource = ? AND namespace = ? AND name = ? AND api_group = ? AND deleted_at IS NULL
		ORDER BY updated_at DESC LIMIT 1`, gr.Resource, namespace, name, gr.Group)
	var r ObjectRow
	var first, updated int64
	var deleted sql.NullInt64
	var data []byte
	err := row.Scan(&r.UID, &r.GVR.Group, &r.GVR.Version, &r.GVR.Resource, &r.Kind, &r.Namespace, &r.Name,
		&first, &updated, &deleted, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read object: %w", err)
	}
	r.FirstSeen, r.UpdatedAt, r.DeletedAt = fromMS(first), fromMS(updated), fromNullMS(deleted)
	return &r, data, nil
}

// AnyLive reports whether an object of a type is stored which is not
// deleted.
func (s *Store) AnyLive(ctx context.Context, gr schema.GroupResource) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM objects WHERE resource = ? AND api_group = ? AND deleted_at IS NULL)`,
		gr.Resource, gr.Group).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", gr, err)
	}
	return exists, nil
}

// CountLive is the number of stored objects of a type which are not
// deleted (index objects_by_group_resource).
func (s *Store) CountLive(ctx context.Context, gr schema.GroupResource) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM objects WHERE api_group = ? AND resource = ? AND deleted_at IS NULL`,
		gr.Group, gr.Resource).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count %s: %w", gr, err)
	}
	return n, nil
}

// LiveObjectsOf calls fn for every object of a type which is not deleted,
// with its JSON.
func (s *Store) LiveObjectsOf(ctx context.Context, gr schema.GroupResource, fn func(row ObjectRow, object []byte) error) error {
	return s.liveObjects(ctx, gr, "", fn)
}

// LiveObjectsIn is LiveObjectsOf for one namespace (index objects_by_name).
func (s *Store) LiveObjectsIn(ctx context.Context, gr schema.GroupResource, namespace string, fn func(row ObjectRow, object []byte) error) error {
	return s.liveObjects(ctx, gr, namespace, fn)
}

func (s *Store) liveObjects(ctx context.Context, gr schema.GroupResource, namespace string, fn func(row ObjectRow, object []byte) error) error {
	query := `SELECT uid, api_group, api_version, resource, kind, namespace, name, first_seen, updated_at, object
		FROM objects WHERE api_group = ? AND resource = ? AND deleted_at IS NULL`
	args := []any{gr.Group, gr.Resource}
	if namespace != "" {
		query += " AND namespace = ?"
		args = append(args, namespace)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY namespace, name", args...)
	if err != nil {
		return fmt.Errorf("read %s: %w", gr, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r ObjectRow
		var first, updated int64
		var data []byte
		if err := rows.Scan(&r.UID, &r.GVR.Group, &r.GVR.Version, &r.GVR.Resource, &r.Kind, &r.Namespace, &r.Name, &first, &updated, &data); err != nil {
			return err
		}
		r.FirstSeen, r.UpdatedAt = fromMS(first), fromMS(updated)
		if err := fn(r, data); err != nil {
			return err
		}
	}
	return rows.Err()
}

// FindingByID returns a stored finding; sql.ErrNoRows if there is none.
func (s *Store) FindingByID(ctx context.Context, id int64) (FindingRow, error) {
	rows, err := s.db.QueryContext(ctx, findingSelect+" WHERE id = ?", id)
	if err != nil {
		return FindingRow{}, fmt.Errorf("read finding %d: %w", id, err)
	}
	found, err := scanFindings(rows)
	if err != nil {
		return FindingRow{}, err
	}
	if len(found) == 0 {
		return FindingRow{}, sql.ErrNoRows
	}
	return found[0], nil
}

// OwnedBy returns up to limit objects (with deleted: also deleted ones)
// with an ownerReference to uid, the owner in namespace ("" if
// cluster-scoped). It reads the JSON of all objects: slow on big
// databases, for a click, not for a list.
func (s *Store) OwnedBy(ctx context.Context, uid, namespace string, deleted bool, limit int) ([]ObjectRow, error) {
	// The dependents of a namespaced owner are in its namespace.
	cond, args := "", []any{uid, uid}
	if !deleted {
		cond = " AND deleted_at IS NULL"
	}
	if namespace != "" {
		cond, args = cond+" AND namespace = ?", append(args, namespace)
	}
	//nolint:gosec // cond is a constant fragment, the values are bound
	rows, err := s.db.QueryContext(ctx, `SELECT uid, api_group, api_version, resource, kind, namespace, name, first_seen, updated_at, deleted_at
		FROM objects o WHERE instr(object, ?) > 0
		AND EXISTS (SELECT 1 FROM json_each(o.object, '$.metadata.ownerReferences') j WHERE json_extract(j.value, '$.uid') = ?)`+cond+`
		ORDER BY api_group, resource, namespace, name LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("read objects owned by %s: %w", uid, err)
	}
	return scanObjectRows(rows)
}

// NamespaceCount is what the database knows of a namespace.
type NamespaceCount struct {
	Namespace string
	Objects   int
	// Changes: revisions since the time asked for which are changes (not
	// stored when konmon first saw the object).
	Changes int
}

// NamespaceCounts returns the objects (not deleted) and the changes since
// since per namespace ("" for cluster-scoped objects).
func (s *Store) NamespaceCounts(ctx context.Context, since time.Time) (map[string]*NamespaceCount, error) {
	result := map[string]*NamespaceCount{}
	get := func(ns string) *NamespaceCount {
		c, ok := result[ns]
		if !ok {
			c = &NamespaceCount{Namespace: ns}
			result[ns] = c
		}
		return c
	}
	rows, err := s.db.QueryContext(ctx, `SELECT namespace, count(*) FROM objects WHERE deleted_at IS NULL GROUP BY namespace`)
	if err != nil {
		return nil, fmt.Errorf("count objects: %w", err)
	}
	for rows.Next() {
		var ns string
		var n int
		if err := rows.Scan(&ns, &n); err != nil {
			_ = rows.Close()
			return nil, err
		}
		get(ns).Objects = n
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT o.namespace, count(*) FROM revisions r JOIN objects o ON o.uid = r.uid
		WHERE r.observed_at >= ? AND r.observed_at > o.first_seen GROUP BY o.namespace`, ms(since))
	if err != nil {
		return nil, fmt.Errorf("count changes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ns string
		var n int
		if err := rows.Scan(&ns, &n); err != nil {
			return nil, err
		}
		get(ns).Changes = n
	}
	return result, rows.Err()
}

// Event is something that happened to an object, for the cluster
// timeline: a condition change, a finding opened or resolved, a deletion.
type Event struct {
	At   time.Time
	Kind string // condition, opened, resolved, deleted
	ObjectRef
	// Condition: the change (Kind condition).
	Condition *HistoryRow
	// Finding (Kind opened or resolved).
	Finding *FindingRow
}

// Events returns what happened in [from, until) (until zero: now), newest
// first, at most limit of each kind; namespace "" means all. Without
// initial, the conditions an object had when konmon first saw it are left
// out: they are no change.
func (s *Store) Events(ctx context.Context, from, until time.Time, namespace string, initial bool, limit int) ([]Event, error) {
	end := int64(math.MaxInt64)
	if !until.IsZero() {
		end = ms(until)
	}
	nsCond, nsArgs := "", []any{}
	if namespace != "" {
		nsCond, nsArgs = " AND o.namespace = ?", []any{namespace}
	}
	var result []Event
	initialCond := ""
	if !initial {
		initialCond = " AND h.observed_at > o.first_seen"
	}
	// Condition changes.
	args := append([]any{ms(from), end}, nsArgs...)
	//nolint:gosec // nsCond and initialCond are constant fragments, the values are bound
	rows, err := s.db.QueryContext(ctx, `SELECT h.observed_at, h.change, h.type, h.status, h.reason, h.message, h.last_transition_time,
		o.uid, o.api_group, o.api_version, o.resource, o.kind, o.namespace, o.name
		FROM condition_history h JOIN objects o ON o.uid = h.uid
		WHERE h.observed_at >= ? AND h.observed_at < ?`+nsCond+initialCond+`
		ORDER BY h.observed_at DESC, h.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("read condition history: %w", err)
	}
	for rows.Next() {
		var h HistoryRow
		var e Event
		var observed int64
		if err := rows.Scan(&observed, &h.Change, &h.Type, &h.Status, &h.Reason, &h.Message, &h.LastTransitionTime,
			&e.UID, &e.GVR.Group, &e.GVR.Version, &e.GVR.Resource, &e.Kind, &e.Namespace, &e.Name); err != nil {
			_ = rows.Close()
			return nil, err
		}
		h.ObservedAt = fromMS(observed)
		e.At, e.Condition = h.ObservedAt, &h
		e.ObjectRef.Kind = e.Kind
		e.Kind = "condition"
		result = append(result, e)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// Findings opened or resolved.
	findingNS := ""
	if namespace != "" {
		findingNS = " AND json_extract(finding, '$.namespace') = ?"
	}
	for _, kind := range []string{"opened", "resolved"} {
		col := "first_seen"
		if kind == "resolved" {
			col = "resolved_at"
		}
		rows, err := s.db.QueryContext(ctx, findingSelect+" WHERE "+col+" >= ? AND "+col+" < ?"+findingNS+
			" ORDER BY "+col+" DESC, id DESC LIMIT ?", append(append([]any{ms(from), end}, nsArgs...), limit)...)
		if err != nil {
			return nil, fmt.Errorf("read findings: %w", err)
		}
		found, err := scanFindings(rows)
		if err != nil {
			return nil, err
		}
		for i := range found {
			f := &found[i]
			at := f.FirstSeen
			if kind == "resolved" {
				at = f.ResolvedAt
			}
			result = append(result, Event{At: at, Kind: kind, Finding: f, ObjectRef: ObjectRef{
				GVR: f.Finding.GVR, Kind: f.Finding.Kind, Namespace: f.Finding.Namespace, Name: f.Finding.Name, UID: f.Finding.UID,
			}})
		}
	}
	// Deletions.
	//nolint:gosec // nsCond is a constant fragment, the values are bound
	rows, err = s.db.QueryContext(ctx, `SELECT o.deleted_at, o.uid, o.api_group, o.api_version, o.resource, o.kind, o.namespace, o.name
		FROM objects o WHERE o.deleted_at >= ? AND o.deleted_at < ?`+nsCond+` ORDER BY o.deleted_at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("read deletions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&at, &e.UID, &e.GVR.Group, &e.GVR.Version, &e.GVR.Resource, &e.ObjectRef.Kind, &e.Namespace, &e.Name); err != nil {
			return nil, err
		}
		e.At, e.Kind = fromMS(at), "deleted"
		result = append(result, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(result, func(a, b Event) int { return b.At.Compare(a.At) })
	return result, nil
}

// OpenedBetween returns how often each finding (by key) was opened in
// [since, until]: a finding which comes and goes flaps.
func (s *Store) OpenedBetween(ctx context.Context, since, until time.Time) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, count(*) FROM findings WHERE first_seen >= ? AND first_seen <= ? GROUP BY key`, ms(since), ms(until))
	if err != nil {
		return nil, fmt.Errorf("count openings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := map[string]int{}
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		result[key] = n
	}
	return result, rows.Err()
}

// OpeningHours returns per finding key how often it was opened (first
// seen) between since and until, and the starts of the hours it was opened
// in, oldest first: grouped in SQL, a key flapping every minute is 168
// hours, not 10k rows.
func (s *Store) OpeningHours(ctx context.Context, since, until time.Time) (map[string]int, map[string][]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, first_seen / 3600000, count(*) FROM findings
		WHERE first_seen >= ? AND first_seen <= ? GROUP BY key, first_seen / 3600000 ORDER BY 2`, ms(since), ms(until))
	if err != nil {
		return nil, nil, fmt.Errorf("read openings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	counts, hours := map[string]int{}, map[string][]time.Time{}
	for rows.Next() {
		var key string
		var hour int64
		var n int
		if err := rows.Scan(&key, &hour, &n); err != nil {
			return nil, nil, err
		}
		counts[key] += n
		hours[key] = append(hours[key], fromMS(hour*3600000))
	}
	return counts, hours, rows.Err()
}

// RevisionBefore returns the rowid of the newest revision of an object
// observed at or before t; sql.ErrNoRows if there is none.
func (s *Store) RevisionBefore(ctx context.Context, uid string, t time.Time) (int64, error) {
	var rowid int64
	err := s.db.QueryRowContext(ctx, `SELECT rowid FROM revisions WHERE uid = ? AND observed_at <= ?
		ORDER BY observed_at DESC, rowid DESC LIMIT 1`, uid, ms(t)).Scan(&rowid)
	return rowid, err
}

// RevisionRowID returns the rowid of the newest revision of an object with
// the resource version; sql.ErrNoRows if there is none.
func (s *Store) RevisionRowID(ctx context.Context, uid, resourceVersion string) (int64, error) {
	var rowid int64
	err := s.db.QueryRowContext(ctx, `SELECT rowid FROM revisions WHERE uid = ? AND resource_version = ?
		ORDER BY observed_at DESC, rowid DESC LIMIT 1`, uid, resourceVersion).Scan(&rowid)
	return rowid, err
}

// LastWrite returns when konmon run last stored a change of an object or a
// condition (zero for an empty database): if it is old, konmon run is not
// running, or the cluster is very quiet.
func (s *Store) LastWrite(ctx context.Context) (time.Time, error) {
	var a, b sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT max(observed_at) FROM revisions), (SELECT max(observed_at) FROM condition_history)`).Scan(&a, &b); err != nil {
		return time.Time{}, fmt.Errorf("read the last write: %w", err)
	}
	t := fromNullMS(a)
	if u := fromNullMS(b); u.After(t) {
		t = u
	}
	return t, nil
}

// CountChanges returns the number of stored changes since then (not the
// revisions stored when konmon first saw an object).
func (s *Store) CountChanges(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM revisions r JOIN objects o ON o.uid = r.uid
		WHERE r.observed_at >= ? AND r.observed_at > o.first_seen`, ms(since)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count changes: %w", err)
	}
	return n, nil
}

// TableCoverage is what a table of the database holds: from when to when,
// how many rows.
type TableCoverage struct {
	Table          string
	Oldest, Newest time.Time
	Rows           int
}

// Coverage returns the time range and number of rows of the tables which
// konmon run records over time.
func (s *Store) Coverage(ctx context.Context) ([]TableCoverage, error) {
	queries := []struct{ table, query string }{
		{"objects", "SELECT min(first_seen), max(updated_at), count(*) FROM objects"},
		{"revisions", "SELECT min(observed_at), max(observed_at), count(*) FROM revisions"},
		{"condition_history", "SELECT min(observed_at), max(observed_at), count(*) FROM condition_history"},
		{"findings", "SELECT min(first_seen), max(last_seen), count(*) FROM findings"},
		{"usage", "SELECT min(bucket), max(bucket), (SELECT count(*) FROM (SELECT DISTINCT bucket FROM usage)) FROM usage"},
		{"volume_usage", "SELECT min(bucket), max(bucket), (SELECT count(*) FROM (SELECT DISTINCT bucket FROM volume_usage)) FROM volume_usage"},
		{"node_boots", "SELECT min(first_seen), max(first_seen), count(*) FROM node_boots"},
	}
	result := make([]TableCoverage, 0, len(queries))
	for _, q := range queries {
		var oldest, newest sql.NullInt64
		c := TableCoverage{Table: q.table}
		if err := s.db.QueryRowContext(ctx, q.query).Scan(&oldest, &newest, &c.Rows); err != nil {
			if strings.Contains(err.Error(), "no such table") {
				continue // an older database
			}
			return nil, fmt.Errorf("coverage of %s: %w", q.table, err)
		}
		c.Oldest, c.Newest = fromNullMS(oldest), fromNullMS(newest)
		result = append(result, c)
	}
	return result, nil
}

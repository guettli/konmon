package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// crashLogsSQL is the crash_logs table: the last log lines of container
// instances which failed (konmon run --store-crash-logs), read once when
// konmon saw them end, so they outlive the next restart and the Pod. One
// row per instance (container_id). logs is NULL if they could not be read
// (error says why). Added without a schema version bump, like usage.
const crashLogsSQL = `
CREATE TABLE IF NOT EXISTS crash_logs (
	uid           TEXT NOT NULL,
	namespace     TEXT NOT NULL,
	pod           TEXT NOT NULL,
	container     TEXT NOT NULL,
	container_id  TEXT NOT NULL,
	restart_count INTEGER NOT NULL,
	finished_at   INTEGER NOT NULL,
	reason        TEXT NOT NULL,
	exit_code     INTEGER NOT NULL,
	fetched_at    INTEGER NOT NULL,
	logs          TEXT,
	error         TEXT NOT NULL,
	owner         TEXT NOT NULL DEFAULT '',
	controller    TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (uid, container, container_id)
);
CREATE INDEX IF NOT EXISTS crash_logs_by_time ON crash_logs(fetched_at);
`

// crashLogsAdded: the columns added after the table, each added to a
// table without it.
var crashLogsAdded = []string{"owner", "controller"}

// createCrashLogs creates the crash_logs table, or adds the columns an
// older konmon did not have, in one transaction (all or nothing).
func createCrashLogs(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, crashLogsSQL); err != nil {
		return err
	}
	for _, col := range crashLogsAdded {
		var n int
		if err := tx.QueryRowContext(ctx,
			`SELECT count(*) FROM pragma_table_info('crash_logs') WHERE name = ?`, col).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE crash_logs ADD COLUMN `+col+` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx,
		`CREATE INDEX IF NOT EXISTS crash_logs_by_namespace ON crash_logs(namespace, fetched_at)`); err != nil {
		return err
	}
	return tx.Commit()
}

// CrashLog is the end of the logs of a container instance which failed.
type CrashLog struct {
	UID, Namespace, Pod, Container string
	// ContainerID of the instance (like containerd://...).
	ContainerID  string
	RestartCount int32
	FinishedAt   time.Time
	// Reason and ExitCode of its termination (OOMKilled, Error).
	Reason    string
	ExitCode  int32
	FetchedAt time.Time
	// Owner: the workload of the Pod (Kind/name, a Deployment, not its
	// ReplicaSet; usage.Owner), Controller its direct controller; empty for
	// a Pod without (and in rows of an older konmon).
	Owner, Controller string
	// Logs: empty with Error set if they could not be read.
	Logs  string
	Error string
	// HasLogs: the logs were read (set by ListCrashLogs, which leaves Logs
	// empty).
	HasLogs bool
}

// AddCrashLog stores c; an instance stored already is kept.
func (tx *Tx) AddCrashLog(c *CrashLog) error {
	var logs any
	if c.Error == "" {
		logs = c.Logs
	}
	_, err := tx.tx.ExecContext(tx.ctx, `
		INSERT INTO crash_logs (uid, namespace, pod, container, container_id, restart_count, finished_at, reason,
			exit_code, fetched_at, logs, error, owner, controller) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (uid, container, container_id) DO NOTHING`,
		c.UID, c.Namespace, c.Pod, c.Container, c.ContainerID, c.RestartCount, ms(c.FinishedAt), c.Reason,
		c.ExitCode, ms(c.FetchedAt), logs, c.Error, c.Owner, c.Controller)
	if err != nil {
		return fmt.Errorf("add crash log: %w", err)
	}
	return nil
}

// HasCrashLog tells whether the instance with containerID of a container
// of the Pod with uid is stored. A database without the table has none.
func (s *Store) HasCrashLog(ctx context.Context, uid, container, containerID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM crash_logs WHERE uid = ? AND container = ? AND container_id = ?`,
		uid, container, containerID).Scan(&n)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return false, nil
		}
		return false, fmt.Errorf("read crash logs: %w", err)
	}
	return n > 0, nil
}

// CrashLogs returns the crash logs of the Pod with uid, newest first. A
// database without the table (an older konmon) has none.
func (s *Store) CrashLogs(ctx context.Context, uid string) ([]CrashLog, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT uid, namespace, pod, container, container_id, restart_count, finished_at, reason, exit_code,
			fetched_at, logs, error
		FROM crash_logs WHERE uid = ? ORDER BY finished_at DESC, container`, uid)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, fmt.Errorf("read crash logs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []CrashLog
	for rows.Next() {
		var c CrashLog
		var finished, fetched int64
		var logs sql.NullString
		if err := rows.Scan(&c.UID, &c.Namespace, &c.Pod, &c.Container, &c.ContainerID, &c.RestartCount, &finished,
			&c.Reason, &c.ExitCode, &fetched, &logs, &c.Error); err != nil {
			return nil, err
		}
		c.FinishedAt, c.FetchedAt, c.Logs = fromMS(finished), fromMS(fetched), logs.String
		result = append(result, c)
	}
	return result, rows.Err()
}

// ListCrashLogs returns the newest limit crash logs (of namespace, all if
// ""; of the Pods of owner, Kind/name, the workload or the direct
// controller, if not ""), newest stored first, without their logs (HasLogs
// tells whether they were read). A database without the table has none.
func (s *Store) ListCrashLogs(ctx context.Context, namespace, owner string, limit int) ([]CrashLog, error) {
	result, err := s.listCrashLogs(ctx, namespace, owner, limit, true)
	// A database of an older konmon opened read-only (konmon web): without
	// owners.
	if err != nil && (strings.Contains(err.Error(), "no such column: owner") ||
		strings.Contains(err.Error(), "no such column: controller")) {
		if owner != "" {
			return nil, nil
		}
		return s.listCrashLogs(ctx, namespace, "", limit, false)
	}
	return result, err
}

func (s *Store) listCrashLogs(ctx context.Context, namespace, owner string, limit int, withOwners bool) ([]CrashLog, error) {
	owners := "owner, controller"
	if !withOwners {
		owners = "'', ''"
	}
	query := `
		SELECT uid, namespace, pod, container, container_id, restart_count, finished_at, reason, exit_code,
			fetched_at, logs IS NOT NULL, error, ` + owners + `
		FROM crash_logs`
	var args []any
	var where []string
	if namespace != "" {
		where = append(where, "namespace = ?")
		args = append(args, namespace)
	}
	if owner != "" {
		where = append(where, "(owner = ? OR controller = ?)")
		args = append(args, owner, owner)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY fetched_at DESC, uid, container LIMIT ?", append(args, limit)...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, fmt.Errorf("read crash logs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []CrashLog
	for rows.Next() {
		var c CrashLog
		var finished, fetched int64
		if err := rows.Scan(&c.UID, &c.Namespace, &c.Pod, &c.Container, &c.ContainerID, &c.RestartCount, &finished,
			&c.Reason, &c.ExitCode, &fetched, &c.HasLogs, &c.Error, &c.Owner, &c.Controller); err != nil {
			return nil, err
		}
		c.FinishedAt, c.FetchedAt = fromMS(finished), fromMS(fetched)
		result = append(result, c)
	}
	return result, rows.Err()
}

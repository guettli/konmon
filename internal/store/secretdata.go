package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// secretDataSQL is the secret_data table: the data of Secrets, encrypted
// with age to the recipients of konmon run --secrets-age-recipient (konmon
// run cannot decrypt it). One row per change of the data. Added without a
// schema version bump, like crash_logs.
const secretDataSQL = `
CREATE TABLE IF NOT EXISTS secret_data (
	uid              TEXT NOT NULL,
	namespace        TEXT NOT NULL,
	name             TEXT NOT NULL,
	resource_version TEXT NOT NULL,
	observed_at      INTEGER NOT NULL,
	ciphertext       BLOB NOT NULL,
	PRIMARY KEY (uid, resource_version)
);
CREATE INDEX IF NOT EXISTS secret_data_by_time ON secret_data(observed_at);
`

// SecretData is a stored, encrypted version of the data of a Secret.
type SecretData struct {
	UID, Namespace, Name, ResourceVersion string
	ObservedAt                            time.Time
	// Ciphertext: age, of the data with uid and resourceVersion (see
	// internal/secretdata).
	Ciphertext []byte
}

// AddSecretData stores d, false if that version is stored already (it is
// kept).
func (tx *Tx) AddSecretData(d *SecretData) (bool, error) {
	res, err := tx.tx.ExecContext(tx.ctx, `
		INSERT INTO secret_data (uid, namespace, name, resource_version, observed_at, ciphertext)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (uid, resource_version) DO NOTHING`,
		d.UID, d.Namespace, d.Name, d.ResourceVersion, ms(d.ObservedAt), d.Ciphertext)
	if err != nil {
		return false, fmt.Errorf("add secret data: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SecretDataHistory returns the stored versions of the data of the Secret
// with uid, newest first, at most limit (all if 0); without ciphertext
// (nil) unless asked for. A database without the table has none.
func (s *Store) SecretDataHistory(ctx context.Context, uid string, limit int, ciphertext bool) ([]SecretData, error) {
	if limit <= 0 {
		limit = -1
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT uid, namespace, name, resource_version, observed_at, CASE WHEN ? THEN ciphertext END FROM secret_data
		WHERE uid = ? ORDER BY observed_at DESC, resource_version DESC LIMIT ?`, ciphertext, uid, limit)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, fmt.Errorf("read secret data: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []SecretData
	for rows.Next() {
		var d SecretData
		var observed int64
		if err := rows.Scan(&d.UID, &d.Namespace, &d.Name, &d.ResourceVersion, &observed, &d.Ciphertext); err != nil {
			return nil, err
		}
		d.ObservedAt = fromMS(observed)
		result = append(result, d)
	}
	return result, rows.Err()
}

// pruneSealedSQL deletes the versions older than the cutoff, but not
// the newest one of a Secret which still exists: it is the data now.
const pruneSealedSQL = `
DELETE FROM secret_data AS s WHERE observed_at < ? AND (
	EXISTS (SELECT 1 FROM secret_data n WHERE n.uid = s.uid AND n.observed_at > s.observed_at)
	OR NOT EXISTS (SELECT 1 FROM objects o WHERE o.uid = s.uid AND o.deleted_at IS NULL))`

// SecretDataVersion returns the stored version rv of the data of the
// Secret with uid; sql.ErrNoRows if there is none.
func (s *Store) SecretDataVersion(ctx context.Context, uid, rv string) (*SecretData, error) {
	d := SecretData{UID: uid, ResourceVersion: rv}
	var observed int64
	err := s.db.QueryRowContext(ctx, `
		SELECT namespace, name, observed_at, ciphertext FROM secret_data WHERE uid = ? AND resource_version = ?`,
		uid, rv).Scan(&d.Namespace, &d.Name, &observed, &d.Ciphertext)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, sql.ErrNoRows
		}
		return nil, err
	}
	d.ObservedAt = fromMS(observed)
	return &d, nil
}

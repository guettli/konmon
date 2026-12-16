package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCrashLogs(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)
	add := func(c CrashLog) {
		t.Helper()
		if err := s.Update(ctx, func(tx *Tx) error { return tx.AddCrashLog(&c) }); err != nil {
			t.Fatal(err)
		}
	}
	add(CrashLog{UID: "u1", Namespace: "ns", Pod: "p", Container: "app", ContainerID: "c1", RestartCount: 1, FinishedAt: t0, Reason: "Error", ExitCode: 1, FetchedAt: t0, Logs: "one"})
	add(CrashLog{UID: "u1", Namespace: "ns", Pod: "p", Container: "app", ContainerID: "c2", RestartCount: 2, FinishedAt: t0.Add(time.Hour), Reason: "OOMKilled", ExitCode: 137, FetchedAt: t0.Add(time.Hour), Error: "gone", Logs: "ignored"})
	// Again: kept as it was.
	add(CrashLog{UID: "u1", Namespace: "ns", Pod: "p", Container: "app", ContainerID: "c1", FetchedAt: t0, Logs: "other"})
	logs, err := s.CrashLogs(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 || logs[0].ContainerID != "c2" || logs[0].Logs != "" || logs[0].Error != "gone" ||
		logs[1].Logs != "one" || logs[1].ExitCode != 1 || !logs[1].FinishedAt.Equal(t0) {
		t.Fatalf("logs: %+v", logs)
	}
	for id, want := range map[string]bool{"c1": true, "c2": true, "c3": false} {
		if has, err := s.HasCrashLog(ctx, "u1", "app", id); err != nil || has != want {
			t.Errorf("has %s: %v %v", id, has, err)
		}
	}
	if err := s.Update(ctx, func(tx *Tx) error { _, err := tx.Prune(t0.Add(time.Minute)); return err }); err != nil {
		t.Fatal(err)
	}
	if logs, _ := s.CrashLogs(ctx, "u1"); len(logs) != 1 || logs[0].ContainerID != "c2" {
		t.Errorf("after prune: %+v", logs)
	}
	// An older database without the table: none.
	if _, err := s.db.ExecContext(ctx, "DROP TABLE crash_logs"); err != nil {
		t.Fatal(err)
	}
	if logs, err := s.CrashLogs(ctx, "u1"); err != nil || logs != nil {
		t.Errorf("no table: %v %v", logs, err)
	}
	if has, err := s.HasCrashLog(ctx, "u1", "app", "c2"); err != nil || has {
		t.Errorf("no table: %v %v", has, err)
	}
	_ = s.Close()
}

func TestListCrashLogs(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "konmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	t0 := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)
	for i, c := range []CrashLog{
		{UID: "u1", Namespace: "a", Pod: "p1", Container: "app", ContainerID: "c1", Reason: "Error", ExitCode: 1, Logs: "SECRET"},
		{UID: "u2", Namespace: "b", Pod: "p2", Container: "app", ContainerID: "c2", Reason: "OOMKilled", ExitCode: 137, Error: "gone"},
		{UID: "u3", Namespace: "a", Pod: "p3", Container: "init", ContainerID: "c3", Reason: "Error", ExitCode: 2, Logs: ""},
	} {
		c.FetchedAt = t0.Add(time.Duration(i) * time.Minute)
		c.FinishedAt = c.FetchedAt
		if err := s.Update(ctx, func(tx *Tx) error { return tx.AddCrashLog(&c) }); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(logs []CrashLog) (r []string) {
		for _, c := range logs {
			r = append(r, c.ContainerID)
		}
		return r
	}
	all, err := s.ListCrashLogs(ctx, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(all); len(got) != 3 || got[0] != "c3" || got[2] != "c1" {
		t.Fatalf("all: %v", got)
	}
	// Without their logs; HasLogs: read (also when empty), not on an error.
	if all[2].Logs != "" || !all[2].HasLogs || all[1].HasLogs || !all[0].HasLogs || all[1].ExitCode != 137 {
		t.Errorf("rows: %+v", all)
	}
	if logs, _ := s.ListCrashLogs(ctx, "a", "", 10); len(logs) != 2 || logs[0].Namespace != "a" || logs[1].Namespace != "a" {
		t.Errorf("namespace a: %+v", logs)
	}
	if logs, _ := s.ListCrashLogs(ctx, "", "", 1); len(logs) != 1 || logs[0].ContainerID != "c3" {
		t.Errorf("limit: %+v", logs)
	}
	if _, err := s.db.ExecContext(ctx, "DROP TABLE crash_logs"); err != nil {
		t.Fatal(err)
	}
	if logs, err := s.ListCrashLogs(ctx, "", "", 10); err != nil || logs != nil {
		t.Errorf("no table: %v %v", logs, err)
	}
}

func TestListCrashLogsOfOwner(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "konmon.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []CrashLog{
		{UID: "u1", Namespace: "a", Container: "app", ContainerID: "c1", Owner: "Deployment/web", Controller: "ReplicaSet/web-1"},
		{UID: "u2", Namespace: "a", Container: "app", ContainerID: "c2", Owner: "Deployment/web", Controller: "ReplicaSet/web-2"},
		{UID: "u3", Namespace: "a", Container: "app", ContainerID: "c3", Owner: "Deployment/db", Controller: "ReplicaSet/db-1"},
		{UID: "u4", Namespace: "b", Container: "app", ContainerID: "c4", Owner: "Deployment/web", Controller: "ReplicaSet/web-1"},
	} {
		c.FetchedAt = time.Unix(int64(i), 0)
		if err := s.Update(ctx, func(tx *Tx) error { return tx.AddCrashLog(&c) }); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		owner string
		want  string
	}{{"Deployment/web", "u2 u1"}, {"ReplicaSet/web-1", "u1"}, {"Deployment/none", ""}} {
		logs, err := s.ListCrashLogs(ctx, "a", tc.owner, 10)
		var got []string
		for _, c := range logs {
			got = append(got, c.UID)
		}
		if err != nil || strings.Join(got, " ") != tc.want {
			t.Errorf("%s: %v %v", tc.owner, got, err)
		}
	}
	// The table of an older konmon (without owner, controller): Open adds
	// them; read-only it lists without owners.
	for _, stmt := range []string{
		"DROP TABLE crash_logs", strings.ReplaceAll(strings.ReplaceAll(crashLogsSQL,
			"owner         TEXT NOT NULL DEFAULT '',", ""), "controller    TEXT NOT NULL DEFAULT '',", ""),
		`INSERT INTO crash_logs (uid, namespace, pod, container, container_id, restart_count, finished_at, reason,
			exit_code, fetched_at, logs, error) VALUES ('old', 'a', 'p', 'app', 'c', 1, 0, 'Error', 1, 0, 'x', '')`,
	} {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	ro, err := OpenExisting(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if logs, err := ro.ListCrashLogs(ctx, "a", "", 10); err != nil || len(logs) != 1 || logs[0].UID != "old" {
		t.Errorf("old read-only: %+v %v", logs, err)
	}
	if logs, err := ro.ListCrashLogs(ctx, "a", "Deployment/web", 10); err != nil || logs != nil {
		t.Errorf("old read-only, owner: %+v %v", logs, err)
	}
	_ = ro.Close()
	// Half migrated (owner, not controller): Open adds the other.
	ro, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ro.db.ExecContext(ctx, "ALTER TABLE crash_logs DROP COLUMN controller"); err != nil {
		t.Fatal(err)
	}
	_ = ro.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	c := CrashLog{UID: "new", Namespace: "a", Container: "app", ContainerID: "c", Owner: "Deployment/web"}
	if err := s.Update(ctx, func(tx *Tx) error { return tx.AddCrashLog(&c) }); err != nil {
		t.Fatal(err)
	}
	if logs, err := s.ListCrashLogs(ctx, "a", "Deployment/web", 10); err != nil || len(logs) != 1 || logs[0].UID != "new" {
		t.Errorf("migrated: %+v %v", logs, err)
	}
}

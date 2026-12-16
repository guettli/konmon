package store

import (
	"context"
	"path/filepath"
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
	ids, err := s.CrashLogIDs(ctx)
	if err != nil || len(ids) != 2 || !ids["c1"] {
		t.Fatalf("ids: %v %v", ids, err)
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
	if ids, err := s.CrashLogIDs(ctx); err != nil || len(ids) != 0 {
		t.Errorf("no table ids: %v %v", ids, err)
	}
	_ = s.Close()
}

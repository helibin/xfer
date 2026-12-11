package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
	"registry-sync/internal/notify"
)

func TestNotificationTimingAcrossRetryAndRestart(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	s := openTest(t, cfg, nil)
	digest, _ := src.image("notification timing fixture", nil)
	src.tag("stable", digest)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	dst.mu.Lock()
	dst.unavailable = true
	dst.mu.Unlock()
	runStep(t, s.taskStep)
	var first, started int64
	var finished sql.NullInt64
	var state string
	if err := s.db.QueryRow(`SELECT first_started_at,started_at,finished_at,state FROM target_tasks`).Scan(&first, &started, &finished, &state); err != nil || first != started || finished.Valid || state != "retry_wait" {
		t.Fatalf("retry timing: first=%d started=%d finished=%v state=%s err=%v", first, started, finished, state, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := execute(t.Context(), s.db, `UPDATE target_tasks SET next_at=0`); err != nil {
		t.Fatal(err)
	}
	dst.mu.Lock()
	dst.unavailable = false
	dst.mu.Unlock()
	runStep(t, s.taskStep)
	var gotFirst int64
	if err := s.db.QueryRow(`SELECT first_started_at,finished_at FROM target_tasks`).Scan(&gotFirst, &finished); err != nil || gotFirst != first || !finished.Valid || finished.Int64 < first {
		t.Fatalf("terminal timing: %d %v %v", gotFirst, finished, err)
	}
	n, err := s.notification(t.Context(), 1, "release")
	if err != nil || n == nil || n.Duration == nil || n.FinishedAt == nil || len(n.Targets) != 1 || n.Targets[0].Duration == nil || n.Targets[0].Attempts != 2 {
		t.Fatalf("notification timing missing: %+v %v", n, err)
	}
	if *n.Targets[0].Duration != time.Duration(finished.Int64-first)*time.Millisecond {
		t.Fatalf("duration does not match persisted timestamps: %+v", n.Targets[0])
	}
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM batches`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate created a batch: %d %v", count, err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM notifications`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate created an outbox entry: %d %v", count, err)
	}
}

func TestSkippedRecoveryStillNotifies(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	var delivered []model.Notification
	s := openTest(t, cfg, func(_ context.Context, _ string, n model.Notification) error {
		delivered = append(delivered, n)
		return nil
	})
	digest, _ := src.image("skipped recovery fixture", nil)
	src.tag("stable", digest)
	dst.deny = true
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	expireBatchRetry(t, s, 1)
	dst.deny = false
	got, _ := dst.image("skipped recovery fixture", nil)
	if got != digest {
		t.Fatal("fixture images differ")
	}
	dst.tag("stable", digest)
	child, err := s.RetryBatch(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	n, err := s.notification(t.Context(), child.Batch.ID, "release")
	if err != nil || n == nil || n.State != "recovered" || len(n.Targets) != 1 || n.Targets[0].State != "skipped" || len(n.RecoveredBatches) != 1 || n.RecoveredBatches[0] != 1 {
		t.Fatalf("skipped recovery lost: %+v %v", n, err)
	}
	runStep(t, s.notificationStep)
	runStep(t, s.notificationStep)
	if len(delivered) != 1 || delivered[0].State != "recovered" {
		t.Fatalf("skipped recovery not delivered once: %+v", delivered)
	}
	var state string
	if err := s.db.QueryRow(`SELECT state FROM notifications WHERE batch_id=?`, child.Batch.ID).Scan(&state); err != nil || state != "sent" {
		t.Fatalf("recovery not settled: %s %v", state, err)
	}
}

func TestQueuedNoticeDoesNotAttributeOldResultsToNewRegistryHost(t *testing.T) {
	src, source := fakeRegistry(t)
	_, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	s := openTest(t, cfg, nil)
	digest, _ := src.image("old endpoint fixture", nil)
	src.tag("stable", digest)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Sources[0].Host = "new-source.invalid"
	cfg.Targets[0].Host = "new-target.invalid"
	var delivered *model.Notification
	s, err := Open(t.Context(), cfg, func(_ context.Context, _ string, n model.Notification) error { delivered = &n; return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runStep(t, s.notificationStep)
	if delivered == nil || delivered.Image != "demo:stable" || delivered.Source.Host != "" || delivered.Targets[0].Image != "demo:stable" || delivered.Targets[0].Registry.Host != "" {
		t.Fatalf("old result attributed to a new registry: %+v", delivered)
	}
	options := notify.Options{SourceURLs: map[string]string{"source": "https://new-source.invalid"}, TargetURLs: map[string]string{"target": "https://new-target.invalid"}}
	card := notify.Render(*delivered, "feishu", options)["card"].(map[string]any)
	payload, err := json.Marshal(card)
	if err != nil || strings.Contains(string(payload), "https://") || strings.Contains(string(payload), "new-source.invalid") || strings.Contains(string(payload), "new-target.invalid") {
		t.Fatalf("old results linked to new registries: %s (%v)", payload, err)
	}
}

func TestNotificationTimingUpgradeV2AndRollback(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "upgrade preserves unknown times", true: "failed upgrade is atomic"}[fail], func(t *testing.T) {
			cfg := testConfig(t, config.Registry{}, config.Registry{})
			db, lock, err := openDB(t.Context(), cfg.Storage.Path, true)
			if err != nil {
				t.Fatal(err)
			}
			if err := execute(t.Context(), db, `CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,checksum TEXT NOT NULL,applied_at INTEGER NOT NULL)`); err != nil {
				t.Fatal(err)
			}
			for i, sqlText := range migrations[:2] {
				if err := execute(t.Context(), db, sqlText); err != nil {
					t.Fatal(err)
				}
				if err := execute(t.Context(), db, `INSERT INTO schema_migrations VALUES(?,?,0)`, i+1, checksum(sqlText)); err != nil {
					t.Fatal(err)
				}
			}
			if err := execute(t.Context(), db, `INSERT INTO source_tags VALUES('source','demo','stable','sha256:fixture',1,1);
			INSERT INTO batches(id,source,repository,tag,digest,generation,revision,created_at) VALUES(1,'source','demo','stable','sha256:fixture',1,'fixture',1);
			INSERT INTO target_tasks(batch_id,target,repository,state,attempts,started_at) VALUES(1,'target','demo','retry_wait',1,123)`); err != nil {
				t.Fatal(err)
			}
			if fail {
				if err := execute(t.Context(), db, `CREATE TRIGGER fail_v3 BEFORE INSERT ON schema_migrations WHEN NEW.version=3 BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(db.Close(), lock.Close()); err != nil {
				t.Fatal(err)
			}
			s, err := Open(t.Context(), cfg, nil, nil)
			if fail {
				if err == nil {
					s.Close()
					t.Fatal("expected migration failure")
				}
				db, lock, err = openDB(t.Context(), cfg.Storage.Path, false)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				defer lock.Close()
				var version, columns int
				if err := db.QueryRow(`SELECT max(version) FROM schema_migrations`).Scan(&version); err != nil || version != 2 {
					t.Fatalf("version changed: %d %v", version, err)
				}
				if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('target_tasks') WHERE name IN ('first_started_at','finished_at')`).Scan(&columns); err != nil || columns != 0 {
					t.Fatalf("partial schema committed: %d %v", columns, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var first, finished sql.NullInt64
			if err := s.db.QueryRow(`SELECT first_started_at,finished_at FROM target_tasks`).Scan(&first, &finished); err != nil || first.Valid || finished.Valid {
				t.Fatalf("fabricated historical timestamps: %v %v %v", first, finished, err)
			}
			runStep(t, s.taskStep)
			if err := s.db.QueryRow(`SELECT first_started_at FROM target_tasks`).Scan(&first); err != nil || first.Valid {
				t.Fatalf("historical retry gained a false first start: %v %v", first, err)
			}
		})
	}
}

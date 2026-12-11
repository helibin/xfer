package service

import (
	"errors"
	"testing"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

func TestUpgradeV3PreservesProviderEventsTasksAndOutbox(t *testing.T) {
	source, src := fakeRegistry(t)
	_, dst := fakeRegistry(t)
	dig, _ := source.image("schema3", nil)
	source.tag("stable", dig)
	cfg := testConfig(t, src, dst)
	revision := config.Revision(cfg)
	db, lock, err := openDB(t.Context(), cfg.Storage.Path, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := execute(t.Context(), db, `CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,checksum TEXT NOT NULL,applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for i, migration := range migrations[:3] {
		if err := execute(t.Context(), db, migration); err != nil {
			t.Fatal(err)
		}
		if err := execute(t.Context(), db, `INSERT INTO schema_migrations VALUES(?,?,0)`, i+1, checksum(migration)); err != nil {
			t.Fatal(err)
		}
	}
	for _, event := range []struct{ id, typ string }{{"old-zot", "zotregistry.image.updated"}, {"old-harbor", model.HarborDefaultPush}} {
		if err := execute(t.Context(), db, `INSERT INTO events(source,ce_source,ce_id,type,repository,reference,digest,hash,state,created_at,attempts,next_at,error)
		VALUES('source','ce',?,?,'demo','stable',?,'old-hash','retry_wait',123,2,456,'registry_unavailable')`, event.id, event.typ, dig); err != nil {
			t.Fatal(err)
		}
	}
	if err := execute(t.Context(), db, `INSERT INTO source_tags VALUES('source','demo','stable',?1,1,123);
	INSERT INTO batches(id,source,repository,tag,digest,generation,revision,state,created_at) VALUES(42,'source','demo','stable',?1,1,?2,'running',123);
	INSERT INTO destinations(target,repository,tag,source,source_repository,digest,generation,revision) VALUES('target','demo','stable','source','demo',?1,1,?2);
	INSERT INTO target_tasks(id,batch_id,target,repository,state,attempts,started_at,first_started_at) VALUES(51,42,'target','demo','copying',2,123,100);
	INSERT INTO task_channels VALUES(51,'release');
	INSERT INTO notifications(id,batch_id,channel,state,attempts,next_at,error) VALUES(71,42,'release','retry_wait',2,456,'send_failed')`, dig, revision); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Close(), lock.Close()); err != nil {
		t.Fatal(err)
	}
	cfg.Sources[0].Providers = []config.Provider{{Type: config.SourceHarbor}}
	s := openTest(t, cfg, nil)
	if config.Revision(cfg) != revision {
		t.Fatal("provider switch invalidated historical tasks")
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM events WHERE ((ce_id='old-zot' AND provider='zot') OR (ce_id='old-harbor' AND provider='harbor'))
	AND state='retry_wait' AND attempts=2 AND next_at=456 AND error='registry_unavailable' AND created_at=123`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("historical inbox changed: count=%d err=%v", count, err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM notifications WHERE id=71 AND batch_id=42 AND channel='release' AND state='retry_wait' AND attempts=2 AND next_at=456 AND error='send_failed'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("historical outbox changed: count=%d err=%v", count, err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM target_tasks WHERE id=51 AND batch_id=42 AND state='retry_wait' AND attempts=1 AND first_started_at=100`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("historical task recovery changed: count=%d err=%v", count, err)
	}
	runStep(t, s.taskStep)
	batch, err := s.Batch(t.Context(), 42)
	if err != nil || batch.State != "succeeded" || batch.Tasks[0].ID != 51 || batch.Tasks[0].Attempts != 2 {
		t.Fatalf("historical task did not execute: %+v err=%v", batch, err)
	}
	// Identical CE identity in another provider must not conflict with the migrated inbox.
	e := model.Event{SourceID: "source", Provider: "harbor", Source: "ce", ID: "old-zot", Type: model.HarborDefaultPush, Repository: "demo", Reference: "stable", Digest: dig, Hash: "new-provider-hash"}
	if duplicate, err := s.Submit(t.Context(), e); err != nil || duplicate {
		t.Fatalf("provider identities collided after migration: duplicate=%v err=%v", duplicate, err)
	}
}

package service

import (
	"context"
	"testing"
	"time"

	"registry-sync/internal/model"
)

func TestWebhookOnlyDoesNotScanHistoryOrRepairFailures(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	cfg.Reconcile.Enabled = false
	cfg.Reconcile.Interval = 10 * time.Millisecond
	cfg.Policies[0].Include = []string{"*"}
	s := openTest(t, cfg, nil)
	digest, _ := src.image("webhook only", nil)
	src.tag("historical", digest)
	src.tag("stable", digest)
	dst.deny = true
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	wait := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !check() {
			if time.Now().After(deadline) {
				t.Fatal("scheduler condition timeout")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	assertCounts := func(batches int) {
		t.Helper()
		var scans, count int
		if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM reconcile_runs),(SELECT count(*) FROM batches)`).Scan(&scans, &count); err != nil || scans != 0 || count != batches {
			t.Fatalf("scans=%d batches=%d want=%d err=%v", scans, count, batches, err)
		}
	}
	wait(func() bool { return s.Ready(t.Context()) == nil })
	time.Sleep(10 * cfg.Reconcile.Interval)
	assertCounts(0)
	digestEvent := model.Event{ID: "digest-only", SourceID: "source", Source: "zotregistry.dev", Type: "zotregistry.image.updated", Repository: "demo", Reference: digest, Digest: digest, Hash: "digest-only"}
	if _, err := s.Submit(t.Context(), digestEvent); err != nil {
		t.Fatal(err)
	}
	wait(func() bool {
		var state string
		return s.db.QueryRow(`SELECT state FROM events WHERE ce_id='digest-only'`).Scan(&state) == nil && state == "ignored"
	})
	assertCounts(0)
	event := model.Event{ID: "failed-push", SourceID: "source", Source: "zotregistry.dev", Type: "zotregistry.image.updated", Repository: "demo", Reference: "stable", Hash: "failed-push"}
	if _, err := s.Submit(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	wait(func() bool {
		b, err := s.Batch(t.Context(), 1)
		return err == nil && b.State == "failed"
	})
	dst.mu.Lock()
	dst.deny = false
	dst.mu.Unlock()
	if err := execute(t.Context(), s.db, `UPDATE destinations SET cooldown_until=0`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * cfg.Reconcile.Interval)
	assertCounts(1)
	src.tag("fresh", digest)
	event.ID, event.Reference, event.Hash = "fresh-push", "fresh", "fresh-push"
	if _, err := s.Submit(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	wait(func() bool {
		b, err := s.Batch(t.Context(), 2)
		return err == nil && b.State == "succeeded"
	})
	assertCounts(2)
	dst.mu.Lock()
	defer dst.mu.Unlock()
	if dst.tags["fresh"] != digest || dst.tags["historical"] != "" || dst.tags["stable"] != "" {
		t.Fatalf("unexpected target tags: %v", dst.tags)
	}
}

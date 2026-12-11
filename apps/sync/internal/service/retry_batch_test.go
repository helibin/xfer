package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

var retryKey = tagKey{"source", "demo", "stable"}

func expireBatchRetry(t *testing.T, s *Service, id int64) {
	t.Helper()
	if err := execute(t.Context(), s.db, `UPDATE batches SET finished_at=? WHERE id=?`, now()-batchRetryCooldown.Milliseconds(), id); err != nil {
		t.Fatal(err)
	}
}

func requireRetryError(t *testing.T, s *Service, id int64, want error) {
	t.Helper()
	if result, err := s.RetryBatch(t.Context(), id); !errors.Is(err, want) || result.Created {
		t.Fatalf("retry #%d: %+v, %v; want %v", id, result, err, want)
	}
}

func TestRetryBatchFailedDestinationAndReplay(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	_, healthy := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	healthy.ID = "healthy"
	cfg.Targets = append(cfg.Targets, config.Target{Registry: healthy})
	cfg.Policies[0].Destinations = append(cfg.Policies[0].Destinations, config.Destination{Target: healthy.ID})
	s := openTest(t, cfg, nil)
	digest, _ := src.image("partial", nil)
	src.tag("stable", digest)
	dst.deny = true
	if err := s.queueObservation(t.Context(), retryKey, false); err != nil {
		t.Fatal(err)
	}
	requireRetryError(t, s, 99, model.ErrNotFound)
	requireRetryError(t, s, 1, model.ErrBatchNotRetryable)
	runStep(t, s.taskStep)
	runStep(t, s.taskStep)
	original, err := s.Batch(t.Context(), 1)
	if err != nil || original.State != "partial_failed" || original.FinishedAt == nil || original.CreatedAt.After(*original.FinishedAt) || original.CreatedAt.IsZero() {
		t.Fatalf("original: %+v, %v", original, err)
	}
	requireRetryError(t, s, 1, model.ErrRetryTooSoon)
	expireBatchRetry(t, s, 1)

	until, cooldown := now()+time.Hour.Milliseconds(), now()+2*time.Hour.Milliseconds()
	if err := execute(t.Context(), s.db, `UPDATE destinations SET unknown_until=?, cooldown_until=?, publish_digest=? WHERE target='target'`, until, cooldown, digest); err != nil {
		t.Fatal(err)
	}
	type reply struct {
		result model.RetryResult
		err    error
	}
	start := make(chan struct{})
	results := make(chan reply, 8)
	for range cap(results) {
		go func() {
			<-start
			result, err := s.RetryBatch(t.Context(), 1)
			results <- reply{result, err}
		}()
	}
	close(start)
	created := 0
	for range cap(results) {
		r := <-results
		if r.result.Created {
			created++
		}
		b := r.result.Batch
		if r.err != nil || b.ID != 2 || b.State != "pending" || b.RetryOf == nil || *b.RetryOf != 1 || b.FinishedAt != nil ||
			len(b.Tasks) != 1 || b.Tasks[0].Target != "target" || b.Tasks[0].Attempts != 0 {
			t.Fatalf("retry: %+v, %v", r.result, r.err)
		}
	}
	if created != 1 {
		t.Fatalf("created %d retry batches", created)
	}
	var savedUntil, savedCooldown int64
	var savedDigest string
	if err := s.db.QueryRow(`SELECT unknown_until,cooldown_until,publish_digest FROM destinations WHERE target='target'`).Scan(&savedUntil, &savedCooldown, &savedDigest); err != nil || savedUntil != until || savedCooldown != cooldown || savedDigest != digest {
		t.Fatalf("publish intent: %d %d %q, %v", savedUntil, savedCooldown, savedDigest, err)
	}
	runStep(t, s.taskStep)
	var attempts int
	var nextAt int64
	if err := s.db.QueryRow(`SELECT attempts,next_at FROM target_tasks WHERE batch_id=2`).Scan(&attempts, &nextAt); err != nil || attempts != 0 || nextAt != until {
		t.Fatalf("worker did not wait for unknown publish: attempts=%d next=%d, %v", attempts, nextAt, err)
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	src.mu.Lock()
	src.deny = true
	src.mu.Unlock()
	s = openTest(t, cfg, nil)
	replay, err := s.RetryBatch(t.Context(), 1)
	if err != nil || replay.Created || replay.Batch.ID != 2 {
		t.Fatalf("replay after restart: %+v, %v", replay, err)
	}
	original, err = s.Batch(t.Context(), 1)
	if err != nil || original.State != "partial_failed" || original.RetryBatchID == nil || *original.RetryBatchID != 2 || len(original.Tasks) != 2 {
		t.Fatalf("preserved original: %+v, %v", original, err)
	}
}

func TestRetryBatchUncoveredFailureAfterReconcile(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	second, targetB := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	targetB.ID = "second"
	cfg.Targets = append(cfg.Targets, config.Target{Registry: targetB})
	cfg.Policies[0].Destinations = append(cfg.Policies[0].Destinations, config.Destination{Target: targetB.ID})
	s := openTest(t, cfg, nil)
	digest, _ := src.image("uncovered", nil)
	src.tag("stable", digest)
	dst.deny, second.deny = true, true
	if err := s.queueObservation(t.Context(), retryKey, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	runStep(t, s.taskStep)
	expireBatchRetry(t, s, 1)
	dst.mu.Lock()
	dst.deny = false
	dst.mu.Unlock()
	if err := execute(t.Context(), s.db, `UPDATE destinations SET cooldown_until=0 WHERE target='target'`); err != nil {
		t.Fatal(err)
	}
	if err := s.queueObservation(t.Context(), retryKey, true); err != nil {
		t.Fatal(err)
	}
	requireRetryError(t, s, 1, model.ErrBatchNotRetryable)
	runStep(t, s.taskStep)
	if text, err := s.notice(t.Context(), 1, "release"); err != nil || !strings.Contains(text, "second (") || strings.Contains(text, "target (") {
		t.Fatalf("old notice after partial recovery: %q, %v", text, err)
	}
	second.mu.Lock()
	second.deny = false
	second.mu.Unlock()
	result, err := s.RetryBatch(t.Context(), 1)
	if err != nil || !result.Created || result.Batch.ID != 3 || len(result.Batch.Tasks) != 1 || result.Batch.Tasks[0].Target != "second" {
		t.Fatalf("remaining failure retry: %+v, %v", result, err)
	}
	runStep(t, s.taskStep)
	if text, err := s.notice(t.Context(), 1, "release"); err != nil || text != "" {
		t.Fatalf("stale failure notice: %q, %v", text, err)
	}
	if text, err := s.notice(t.Context(), 3, "release"); err != nil || !strings.Contains(text, "已恢复此前失败批次：1") {
		t.Fatalf("recovery notice: %q, %v", text, err)
	}
}

func TestRetryBatchRejectsChangedState(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"observed", model.ErrSourceChanged}, {"remote", model.ErrSourceChanged}, {"missing", model.ErrSourceChanged},
		{"unavailable", model.ErrSourceUnavailable}, {"policy", model.ErrPolicyChanged},
		{"owner", model.ErrBatchNotRetryable}, {"conflict", model.ErrBatchNotRetryable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, source := fakeRegistry(t)
			dst, target := fakeRegistry(t)
			cfg := testConfig(t, source, target)
			s := openTest(t, cfg, nil)
			digest, _ := src.image("first", nil)
			changed, _ := src.image("second", nil)
			src.tag("stable", digest)
			dst.deny = true
			if err := s.queueObservation(t.Context(), retryKey, false); err != nil {
				t.Fatal(err)
			}
			runStep(t, s.taskStep)
			expireBatchRetry(t, s, 1)
			switch tc.name {
			case "observed":
				src.tag("stable", changed)
				if err := s.queueObservation(t.Context(), retryKey, false); err != nil {
					t.Fatal(err)
				}
				src.tag("stable", digest)
			case "remote":
				src.tag("stable", changed)
			case "missing":
				if text, err := s.notice(t.Context(), 1, "release"); err != nil || !strings.Contains(text, "target (") {
					t.Fatalf("expected failure notice before deletion: %q, %v", text, err)
				}
				src.mu.Lock()
				delete(src.tags, "stable")
				src.mu.Unlock()
			case "unavailable":
				src.mu.Lock()
				src.deny = true
				src.mu.Unlock()
			case "policy":
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				cfg.Policies[0].Destinations[0].Prefix = "new/"
				s = openTest(t, cfg, nil)
			case "owner":
				if err := execute(t.Context(), s.db, `UPDATE destinations SET source='other'`); err != nil {
					t.Fatal(err)
				}
			case "conflict":
				if err := execute(t.Context(), s.db, `UPDATE destinations SET conflict_revision=revision`); err != nil {
					t.Fatal(err)
				}
			}
			requireRetryError(t, s, 1, tc.want)
			var retries int
			if err := s.db.QueryRow(`SELECT count(*) FROM batches WHERE recovery_of=1`).Scan(&retries); err != nil || retries != 0 {
				t.Fatalf("rejected retry persisted: %d, %v", retries, err)
			}
			if tc.name == "remote" || tc.name == "missing" {
				want := changed
				if tc.name == "missing" {
					want = ""
					if text, err := s.notice(t.Context(), 1, "release"); err != nil || text != "" {
						t.Fatalf("failure notice after source deletion: %q, %v", text, err)
					}
				}
				var generation int64
				var observed string
				if err := s.db.QueryRow(`SELECT generation,digest FROM source_tags`).Scan(&generation, &observed); err != nil || generation != 2 || observed != want {
					t.Fatalf("remote change not recorded: %d %q, %v", generation, observed, err)
				}
				src.tag("stable", digest)
				if err := s.queueObservation(t.Context(), retryKey, false); err != nil {
					t.Fatal(err)
				}
				if err := s.db.QueryRow(`SELECT generation FROM source_tags`).Scan(&generation); err != nil || generation != 3 {
					t.Fatalf("rollback should advance generation again: %d, %v", generation, err)
				}
			}
		})
	}
}

func TestRetryBatchRevalidatesAfterHead(t *testing.T) {
	for _, change := range []string{"reconcile", "ownership"} {
		t.Run(change, func(t *testing.T) {
			src, source := fakeRegistry(t)
			dst, target := fakeRegistry(t)
			var block atomic.Bool
			entered, resume := make(chan struct{}, 1), make(chan struct{})
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead && strings.HasSuffix(r.URL.Path, "/manifests/stable") && block.CompareAndSwap(true, false) {
					entered <- struct{}{}
					select {
					case <-resume:
					case <-r.Context().Done():
						return
					}
				}
				src.serve(w, r)
			}))
			defer proxy.Close()
			releaseHead := sync.OnceFunc(func() { close(resume) })
			defer releaseHead()
			source.Host = strings.TrimPrefix(proxy.URL, "http://")
			cfg := testConfig(t, source, target)
			s := openTest(t, cfg, nil)
			digest, _ := src.image("race", nil)
			src.tag("stable", digest)
			dst.deny = true
			if err := s.queueObservation(t.Context(), retryKey, false); err != nil {
				t.Fatal(err)
			}
			runStep(t, s.taskStep)
			expireBatchRetry(t, s, 1)

			block.Store(true)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := s.RetryBatch(ctx, 1)
				result <- err
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("retry never reached source HEAD")
			}
			if change == "reconcile" {
				dst.mu.Lock()
				dst.deny = false
				dst.mu.Unlock()
				if err := execute(ctx, s.db, `UPDATE destinations SET cooldown_until=0`); err != nil {
					t.Fatal(err)
				}
				if err := s.probe(ctx, retryKey, observation{digest: digest, generation: 1, matches: []config.Match{{Target: "target", Repository: "demo"}}}); err != nil {
					t.Fatal(err)
				}
			} else if err := execute(ctx, s.db, `UPDATE destinations SET source='other',conflict_revision=revision`); err != nil {
				t.Fatal(err)
			}
			releaseHead()
			if err := <-result; !errors.Is(err, model.ErrBatchNotRetryable) {
				t.Fatalf("retry after %s: %v", change, err)
			}
			var retries int
			if err := s.db.QueryRow(`SELECT count(*) FROM batches WHERE recovery_of=1`).Scan(&retries); err != nil || retries != 0 {
				t.Fatalf("unexpected retry batch: %d, %v", retries, err)
			}
		})
	}
}

func TestRetryBatchBeforeReconcileAndSourceChange(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	s := openTest(t, testConfig(t, source, target), nil)
	digest, _ := src.image("failed", nil)
	changed, _ := src.image("changed", nil)
	src.tag("stable", digest)
	dst.deny = true
	if err := s.queueObservation(t.Context(), retryKey, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	expireBatchRetry(t, s, 1)
	dst.mu.Lock()
	dst.deny = false
	dst.mu.Unlock()
	if err := execute(t.Context(), s.db, `UPDATE destinations SET cooldown_until=0`); err != nil {
		t.Fatal(err)
	}
	result, err := s.RetryBatch(t.Context(), 1)
	if err != nil || !result.Created {
		t.Fatalf("retry: %+v, %v", result, err)
	}
	if err := s.queueObservation(t.Context(), retryKey, true); err != nil {
		t.Fatal(err)
	}
	page, err := s.Batches(t.Context(), model.BatchFilter{})
	if err != nil || len(page.Items) != 2 || page.Items[0].ID != result.Batch.ID {
		t.Fatalf("reconcile must reuse the active retry: %+v, %v", page, err)
	}

	src.tag("stable", changed)
	runStep(t, s.taskStep)
	obsolete, err := s.Batch(t.Context(), result.Batch.ID)
	if err != nil || obsolete.State != "superseded" {
		t.Fatalf("old retry after source change: %+v, %v", obsolete, err)
	}
	runStep(t, s.taskStep)
	dst.mu.Lock()
	defer dst.mu.Unlock()
	if len(dst.published) != 1 || dst.published[0] != changed {
		t.Fatalf("only the current digest may be published: %v", dst.published)
	}
}

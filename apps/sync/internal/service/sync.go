package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"registry-sync/internal/config"
)

var (
	collision     = failure{code: "destination_ownership_conflict"}
	sourceMissing = failure{code: "source_missing"}
	policyInvalid = failure{code: "policy_invalid"}
)

type observation struct {
	digest     string
	generation int64
	matches    []config.Match
}

type task struct {
	id, batch, generation int64
	attempt               int
	source, destination   tagKey
	digest, revision      string
}

type outcome struct {
	state    string
	err      error
	next     int64
	readBack bool
}

var errSettle = errors.New("queue_settlement_failed")

func (s *Service) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.ready.Store(ctx.Err() == nil)
	run := func(ctx context.Context, step func(context.Context) (bool, error)) {
		if s.work(ctx, step) {
			s.ready.Store(false)
			cancel()
		}
	}
	var wg sync.WaitGroup
	start := func(fn func(context.Context)) {
		wg.Go(func() { fn(ctx) })
	}
	start(func(ctx context.Context) { run(ctx, s.eventStep) })
	for range s.cfg.Workers.Sync {
		start(func(ctx context.Context) { run(ctx, s.taskStep) })
	}
	for range s.cfg.Workers.Notify {
		start(func(ctx context.Context) { run(ctx, s.notificationStep) })
	}
	if s.cfg.Reconcile.Enabled {
		start(s.reconcileLoop)
	}
	<-ctx.Done()
	s.ready.Store(false)
	wg.Wait()
}

func (s *Service) work(ctx context.Context, step func(context.Context) (bool, error)) bool {
	for ctx.Err() == nil {
		worked, err := step(ctx)
		if err != nil && ctx.Err() == nil {
			s.dbErrors.Inc()
			s.logger.Error("queue operation failed", "error_code", storage.code)
			if errors.Is(err, errSettle) {
				return true
			}
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(150 * time.Millisecond):
		}
	}
	return false
}

func (s *Service) eventStep(ctx context.Context) (bool, error) {
	var id int64
	var attempt int
	var key tagKey
	var reference, provider string
	err := s.db.QueryRowContext(ctx, `UPDATE events SET state='processing',attempts=attempts+1 WHERE id=(
		SELECT id FROM events WHERE state IN ('pending','retry_wait') AND next_at<=? ORDER BY next_at,id LIMIT 1)
		RETURNING id,source,provider,repository,reference,attempts`, now()).Scan(&id, &key.registry, &provider, &key.repository, &reference, &attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	job, cancel := context.WithTimeout(ctx, s.cfg.Workers.TaskTimeout)
	defer cancel()
	var op error
	state, code, next := "processed", "", int64(0)
	if r := s.sources[key.registry]; r == nil {
		op = policyInvalid
	} else if strings.Contains(reference, ":") {
		if s.cfg.Reconcile.Enabled {
			op = r.list(job, key.repository, func(tag string) error { key.tag = tag; return s.queueObservation(job, key, false) })
		} else {
			state = "ignored"
		}
	} else {
		key.tag = reference
		op = s.queueObservation(job, key, false)
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if op != nil {
		f := problem(op)
		code = f.code
		switch {
		case errors.Is(op, missing), errors.Is(op, sourceMissing):
			state, code = "ignored", sourceMissing.code
		case f.retry && attempt < s.cfg.Workers.MaxAttempts:
			state, next = "retry_wait", s.retry(attempt, f.after)
		default:
			state = "failed"
		}
	}
	err = settle(ctx, func() error {
		return execute(ctx, s.db, `UPDATE events SET state=?,next_at=?,error=? WHERE id=?`, state, next, code, id)
	})
	if err == nil {
		level := slog.LevelInfo
		if op != nil {
			level = slog.LevelWarn
		}
		if state == "failed" {
			level = slog.LevelError
		}
		attrs := []any{"event_id", id, "source", key.registry, "provider", provider, "repository", key.repository, "reference", reference, "state", state, "attempt", attempt}
		if code != "" {
			attrs = append(attrs, "error_code", code)
		}
		if next != 0 {
			attrs = append(attrs, "next_retry_at", time.UnixMilli(next).UTC())
		}
		if state == "ignored" && op == nil {
			attrs = append(attrs, "reason", "digest_reference_requires_reconcile")
		}
		s.logger.Log(ctx, level, "event_processed", attrs...)
	}
	return true, err
}

func (s *Service) queueObservation(ctx context.Context, key tagKey, probe bool) error {
	unlock, err := s.sourceKeys.lock(ctx, key)
	if err != nil {
		return err
	}
	obs, err := s.observe(ctx, key)
	unlock()
	if err != nil && !errors.Is(err, collision) {
		return err
	}
	if !probe && err == nil && len(obs.matches) == 0 && obs.digest == "" {
		s.logger.Info("sync_ignored", "source", key.registry, "repository", key.repository, "tag", key.tag, "reason", "no_matching_policy")
	}
	if probe {
		if probeErr := s.probe(ctx, key, obs); probeErr != nil {
			return probeErr
		}
	}
	return err
}

// observe is called with the source Tag lock held through the observation and commit.
func (s *Service) observe(ctx context.Context, key tagKey) (observation, error) {
	var obs observation
	src := s.sources[key.registry]
	if src == nil {
		return obs, policyInvalid
	}
	matches, err := config.Matches(s.cfg, key.registry, key.repository, key.tag)
	if err != nil {
		return obs, policyInvalid
	}
	obs.matches = matches
	if len(matches) == 0 {
		return obs, nil
	}
	rf, err := src.reference(key.repository, key.tag)
	if err != nil {
		return obs, err
	}
	obs.digest, err = src.head(ctx, rf)
	if err != nil && !errors.Is(err, missing) {
		return obs, err
	}
	return s.recordObservation(ctx, key, obs.digest, matches, errors.Is(err, missing))
}

// The caller holds the source lock and supplies the digest from its authoritative HEAD.
func (s *Service) recordObservation(ctx context.Context, key tagKey, digest string, matches []config.Match, gone bool) (observation, error) {
	obs := observation{digest: digest, matches: matches}
	var conflicted []config.Match
	err := transaction(ctx, s.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO source_tags VALUES(?,?,?,?,1,?) ON CONFLICT(source,repository,tag) DO UPDATE SET
			generation=generation+(source_tags.digest<>excluded.digest), digest=excluded.digest, observed_at=excluded.observed_at RETURNING generation`,
			key.registry, key.repository, key.tag, obs.digest, now()).Scan(&obs.generation); err != nil {
			return err
		}
		if gone {
			return nil
		}
		obs.matches = nil
		for _, m := range matches {
			var owner, repo, blockedRevision string
			err := tx.QueryRowContext(ctx, `SELECT source,source_repository,conflict_revision FROM destinations WHERE target=? AND repository=? AND tag=?`, m.Target, m.Repository, key.tag).Scan(&owner, &repo, &blockedRevision)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if blockedRevision == s.revision {
				conflicted = append(conflicted, m)
				continue
			}
			if err == nil && (owner != key.registry || repo != key.repository) {
				old, err := config.Matches(s.cfg, owner, repo, key.tag)
				if err != nil || containsMatch(old, m.Target, m.Repository) {
					conflicted = append(conflicted, m)
					if err := execute(ctx, tx, `UPDATE destinations SET conflict_revision=? WHERE target=? AND repository=? AND tag=?`, s.revision, m.Target, m.Repository, key.tag); err != nil {
						return err
					}
					continue
				}
			}
			obs.matches = append(obs.matches, m)
			if err := execute(ctx, tx, `INSERT INTO destinations(target,repository,tag,source,source_repository,digest,generation,revision) VALUES(?,?,?,?,?,?,?,?)
				ON CONFLICT(target,repository,tag) DO UPDATE SET source=excluded.source,source_repository=excluded.source_repository,
				digest=excluded.digest,generation=excluded.generation,revision=excluded.revision`, m.Target, m.Repository, key.tag,
				key.registry, key.repository, obs.digest, obs.generation, s.revision); err != nil {
				return err
			}
		}
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO batches(source,repository,tag,digest,generation,revision,created_at)
			VALUES(?,?,?,?,?,?,?) ON CONFLICT(source,repository,tag,generation,revision,round) DO NOTHING RETURNING id`,
			key.registry, key.repository, key.tag, obs.digest, obs.generation, s.revision, now()).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := insertTasks(ctx, tx, id, obs.matches); err != nil {
			return err
		}
		if len(conflicted) == 0 {
			return nil
		}
		if err := insertTasks(ctx, tx, id, conflicted); err != nil {
			return err
		}
		for _, m := range conflicted {
			if err := execute(ctx, tx, `UPDATE target_tasks SET state='failed',error=? WHERE batch_id=? AND target=? AND repository=?`, collision.code, id, m.Target, m.Repository); err != nil {
				return err
			}
		}
		return s.finishBatch(ctx, tx, id)
	})
	if err != nil {
		return obs, storage
	}
	if len(conflicted) != 0 {
		return obs, collision
	}
	if gone {
		return obs, sourceMissing
	}
	return obs, nil
}

func containsMatch(matches []config.Match, target, repo string) bool {
	for _, m := range matches {
		if m.Target == target && m.Repository == repo {
			return true
		}
	}
	return false
}

func insertTasks(ctx context.Context, tx *sql.Tx, batch int64, matches []config.Match) error {
	for _, m := range matches {
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO target_tasks(batch_id,target,repository) VALUES(?,?,?) RETURNING id`, batch, m.Target, m.Repository).Scan(&id); err != nil {
			return err
		}
		for _, channel := range m.Channels {
			if err := execute(ctx, tx, `INSERT INTO task_channels VALUES(?,?)`, id, channel); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) taskStep(ctx context.Context) (bool, error) {
	var t task
	err := transaction(ctx, s.db, func(tx *sql.Tx) error {
		instant := now()
		if err := tx.QueryRowContext(ctx, `UPDATE target_tasks SET state='copying',attempts=attempts+1,
			first_started_at=CASE WHEN started_at IS NULL THEN ? ELSE first_started_at END,started_at=?,deadline_at=? WHERE id=(
			SELECT id FROM target_tasks WHERE state IN ('pending','retry_wait') AND next_at<=? ORDER BY next_at,id LIMIT 1)
			RETURNING id,batch_id,target,repository,attempts`, instant, instant, instant+s.cfg.Workers.TaskTimeout.Milliseconds(), instant).
			Scan(&t.id, &t.batch, &t.destination.registry, &t.destination.repository, &t.attempt); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT source,repository,tag,digest,generation,revision FROM batches WHERE id=?`, t.batch).
			Scan(&t.source.registry, &t.source.repository, &t.source.tag, &t.digest, &t.generation, &t.revision); err != nil {
			return err
		}
		t.destination.tag = t.source.tag
		return execute(ctx, tx, `UPDATE batches SET state='running' WHERE id=?`, t.batch)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	job, cancel := context.WithTimeout(ctx, s.cfg.Workers.TaskTimeout)
	defer cancel()
	started := time.Now()
	s.logger.Info("sync_task_started", "task_id", t.id, "batch_id", t.batch, "source", t.source.registry,
		"repository", t.source.repository, "tag", t.source.tag, "digest", t.digest,
		"target", t.destination.registry, "target_repository", t.destination.repository, "attempt", t.attempt)
	out := s.runTask(ctx, job, t)
	if s.targets[t.destination.registry] != nil && out.next == 0 {
		s.syncDuration.WithLabelValues(t.destination.registry).Observe(time.Since(started).Seconds())
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if errors.Is(out.err, errSettle) {
		return true, out.err
	}
	return true, settle(ctx, func() error { return s.finishTask(ctx, t, out) })
}

func (s *Service) runTask(ctx, job context.Context, t task) outcome {
	src, dst := s.sources[t.source.registry], s.targets[t.destination.registry]
	if src == nil || dst == nil || t.revision != s.revision {
		return outcome{state: "canceled", err: policyInvalid}
	}
	var generation, until int64
	var intent, conflictRevision string
	if err := s.db.QueryRowContext(job, `SELECT generation FROM source_tags WHERE source=? AND repository=? AND tag=?`,
		t.source.registry, t.source.repository, t.source.tag).Scan(&generation); err != nil {
		return outcome{err: storage}
	}
	if generation != t.generation {
		return outcome{state: "superseded"}
	}
	if err := s.db.QueryRowContext(job, `SELECT unknown_until,publish_digest,conflict_revision FROM destinations WHERE target=? AND repository=? AND tag=?`,
		t.destination.registry, t.destination.repository, t.destination.tag).Scan(&until, &intent, &conflictRevision); err != nil {
		return outcome{err: storage}
	}
	if conflictRevision == s.revision {
		return outcome{err: collision}
	}
	if until > now() {
		return outcome{next: until}
	}
	// Revalidate every attempt before copying, including persisted retries after a provider switch.
	unlockCheck, err := s.sourceKeys.lock(job, t.source)
	if err != nil {
		return outcome{err: err}
	}
	checked, err := s.observe(job, t.source)
	unlockCheck()
	if errors.Is(err, sourceMissing) {
		return outcome{state: "superseded", err: err}
	}
	if err != nil && !errors.Is(err, collision) {
		return outcome{err: err}
	}
	if checked.generation != t.generation || checked.digest != t.digest {
		return outcome{state: "superseded"}
	}
	if !containsMatch(checked.matches, t.destination.registry, t.destination.repository) {
		if errors.Is(err, collision) {
			return outcome{err: collision}
		}
		return outcome{state: "canceled", err: policyInvalid}
	}
	sr, err := src.reference(t.source.repository, t.source.tag)
	if err != nil {
		return outcome{err: err}
	}
	tr, err := dst.reference(t.destination.repository, t.destination.tag)
	if err != nil {
		return outcome{err: err}
	}
	current, err := dst.head(job, tr)
	if err != nil && !errors.Is(err, missing) {
		return outcome{err: err}
	}
	if t.attempt > s.cfg.Workers.MaxAttempts && intent == t.digest && current != t.digest {
		return outcome{err: failure{code: "publish_result_unknown", retry: true}}
	}
	if current == t.digest {
		err = dst.verify(job, tr.SetDigest(t.digest))
		if err != nil && !errors.Is(err, missing) && !errors.Is(err, mismatch) {
			return outcome{err: err}
		}
	}
	if current != t.digest || err != nil {
		if err := copyImage(job, src, sr.SetDigest(t.digest), dst, tr.SetDigest(t.digest)); err != nil {
			if errors.Is(err, missing) {
				err = failure{code: "image_content_missing", retry: true}
			}
			return outcome{err: err}
		}
	}
	m, err := dst.get(job, tr.SetDigest(t.digest))
	if err != nil {
		return outcome{err: err}
	}
	unlock, err := s.targetKeys.lock(job, t.destination)
	if err != nil {
		return outcome{err: err}
	}
	defer unlock()
	unlockSource, err := s.sourceKeys.lock(job, t.source)
	if err != nil {
		return outcome{err: err}
	}
	defer unlockSource()
	obs, err := s.observe(job, t.source)
	if errors.Is(err, sourceMissing) {
		return outcome{state: "superseded", err: err}
	}
	if err != nil && !errors.Is(err, collision) {
		return outcome{err: err}
	}
	if obs.generation != t.generation || obs.digest != t.digest {
		return outcome{state: "superseded"}
	}
	if !containsMatch(obs.matches, t.destination.registry, t.destination.repository) {
		if errors.Is(err, collision) {
			return outcome{err: collision}
		}
		return outcome{state: "canceled", err: policyInvalid}
	}
	if err := s.db.QueryRowContext(job, `SELECT unknown_until FROM destinations WHERE target=? AND repository=? AND tag=? AND source=? AND source_repository=? AND generation=? AND revision=?`,
		t.destination.registry, t.destination.repository, t.destination.tag, t.source.registry, t.source.repository, t.generation, t.revision).Scan(&until); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return outcome{state: "superseded"}
		}
		return outcome{err: storage}
	}
	if until > now() {
		return outcome{next: until}
	}
	current, err = dst.head(job, tr)
	if err != nil && !errors.Is(err, missing) {
		return outcome{err: err}
	}
	state := "skipped"
	if current != t.digest {
		if t.attempt > s.cfg.Workers.MaxAttempts {
			return outcome{err: failure{code: "publish_result_unknown", retry: true}}
		}
		deadline, _ := job.Deadline()
		cooldown := max(time.Second, min(30*time.Second, s.cfg.Workers.RetryMax))
		if err := transaction(job, s.db, func(tx *sql.Tx) error {
			if err := execute(job, tx, `UPDATE target_tasks SET state='publishing' WHERE id=?`, t.id); err != nil {
				return err
			}
			result, err := tx.ExecContext(job, `UPDATE destinations SET publish_digest=?,unknown_until=? WHERE target=? AND repository=? AND tag=? AND conflict_revision<>?`,
				t.digest, deadline.Add(cooldown).UnixMilli(), t.destination.registry, t.destination.repository, t.destination.tag, s.revision)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err == nil && n == 0 {
				return collision
			}
			return err
		}); err != nil {
			if errors.Is(err, collision) {
				return outcome{err: err}
			}
			return outcome{err: storage}
		}
		unknown, err := dst.put(job, tr, m)
		if err != nil {
			if unknown || ctx.Err() != nil {
				f := problem(err)
				f.retry = true
				return outcome{err: f, readBack: true}
			}
			if err := settle(ctx, func() error { return s.clearIntent(ctx, t, false) }); err != nil {
				return outcome{err: err}
			}
			return outcome{err: err}
		}
		state = "succeeded"
		current, err = dst.head(job, tr)
		if err != nil || current != t.digest {
			return outcome{err: failure{code: "publish_verification_failed", retry: true}, readBack: true}
		}
	}
	if err := settle(ctx, func() error { return s.clearIntent(ctx, t, true) }); err != nil {
		return outcome{err: err}
	}
	return outcome{state: state}
}

func (s *Service) clearIntent(ctx context.Context, t task, applied bool) error {
	if applied {
		return execute(ctx, s.db, `UPDATE destinations SET publish_digest='',unknown_until=0,cooldown_until=0,applied_digest=?,applied_generation=?
			WHERE target=? AND repository=? AND tag=?`, t.digest, t.generation, t.destination.registry, t.destination.repository, t.destination.tag)
	}
	return execute(ctx, s.db, `UPDATE destinations SET publish_digest='',unknown_until=0 WHERE target=? AND repository=? AND tag=?`,
		t.destination.registry, t.destination.repository, t.destination.tag)
}

func (s *Service) finishTask(ctx context.Context, t task, out outcome) error {
	code := ""
	err := transaction(ctx, s.db, func(tx *sql.Tx) error {
		if out.next != 0 {
			out.state = "retry_wait"
			return execute(ctx, tx, `UPDATE target_tasks SET state='retry_wait',attempts=attempts-1,next_at=? WHERE id=?`, out.next, t.id)
		}
		var f failure
		if out.err != nil {
			f = problem(out.err)
			code = f.code
			if out.state == "" && f.retry && (t.attempt < s.cfg.Workers.MaxAttempts || (out.readBack && t.attempt == s.cfg.Workers.MaxAttempts)) {
				out.state, out.next = "retry_wait", s.retry(t.attempt, f.after)
				return execute(ctx, tx, `UPDATE target_tasks SET state='retry_wait',next_at=?,error=? WHERE id=?`, out.next, code, t.id)
			}
		}
		if out.state == "" {
			out.state = "failed"
		}
		if err := execute(ctx, tx, `UPDATE target_tasks SET state=?,error=?,finished_at=? WHERE id=?`, out.state, code, now(), t.id); err != nil {
			return err
		}
		if out.state == "failed" {
			delay := max(time.Hour, s.cfg.Workers.RetryMax)
			if f.retry {
				delay = s.cfg.Workers.RetryMax
			}
			cooldown := time.Now().Add(delay).UnixMilli()
			if err := execute(ctx, tx, `UPDATE destinations SET cooldown_until=? WHERE target=? AND repository=? AND tag=? AND generation=? AND revision=?`,
				cooldown, t.destination.registry, t.destination.repository, t.destination.tag, t.generation, t.revision); err != nil {
				return err
			}
		}
		return s.finishBatch(ctx, tx, t.batch)
	})
	if err == nil {
		level := slog.LevelInfo
		if out.state == "failed" {
			level = slog.LevelError
		} else if out.state == "retry_wait" {
			level = slog.LevelWarn
		}
		attrs := []any{"task_id", t.id, "batch_id", t.batch, "source", t.source.registry,
			"repository", t.source.repository, "tag", t.source.tag, "digest", t.digest,
			"target", t.destination.registry, "target_repository", t.destination.repository, "attempt", t.attempt, "state", out.state}
		if code != "" {
			attrs = append(attrs, "error_code", code)
		}
		if out.next != 0 {
			attrs = append(attrs, "next_retry_at", time.UnixMilli(out.next).UTC())
		}
		s.logger.Log(ctx, level, "sync_task_finished", attrs...)
	}
	return err
}

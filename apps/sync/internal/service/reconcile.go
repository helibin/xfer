package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"registry-sync/internal/config"
)

func (s *Service) reconcileLoop(ctx context.Context) {
	for ctx.Err() == nil {
		if err := s.Reconcile(ctx); err != nil && ctx.Err() == nil {
			s.logger.Warn("reconcile incomplete", "error_code", problem(err).code)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.cfg.Reconcile.Interval):
		}
	}
}

// Reconcile scans the configured sources; a failed page leaves the run incomplete.
func (s *Service) Reconcile(ctx context.Context) error {
	var result error
	for _, source := range s.cfg.Sources {
		if err := s.reconcileSource(ctx, source.ID); err != nil {
			result = err
		}
	}
	return result
}

func (s *Service) reconcileSource(ctx context.Context, id string) error {
	var run int64
	started := now()
	if err := s.db.QueryRowContext(ctx, `INSERT INTO reconcile_runs(source,state,started_at) VALUES(?,'running',?) RETURNING id`, id, started).Scan(&run); err != nil {
		return storage
	}
	count := 0
	var scanErr error
	reg := s.sources[id]
	err := reg.list(ctx, "", func(repo string) error {
		if err := reg.list(ctx, repo, func(tag string) error {
			count++
			job, cancel := context.WithTimeout(ctx, s.cfg.Workers.TaskTimeout)
			err := s.queueObservation(job, tagKey{id, repo, tag}, true)
			cancel()
			if err != nil && !errors.Is(err, sourceMissing) {
				scanErr = err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Millisecond):
				return nil
			}
		}); err != nil {
			scanErr = err
		}
		return ctx.Err()
	})
	if err == nil {
		err = scanErr
	}
	if err == nil {
		err = s.checkVanishedTags(ctx, id, started)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	state, code := "succeeded", ""
	if err != nil {
		state, code = "failed", problem(err).code
	}
	if updateErr := execute(ctx, s.db, `UPDATE reconcile_runs SET state=?,finished_at=?,count=?,error=? WHERE id=?`, state, now(), count, code, run); updateErr != nil {
		return storage
	}
	return err
}

// Tags removed from the source catalog still need an authoritative read before marking them missing.
func (s *Service) checkVanishedTags(ctx context.Context, id string, started int64) error {
	var last tagKey
	for {
		var keys []tagKey
		if err := query(ctx, s.db, `SELECT repository,tag FROM source_tags WHERE source=? AND observed_at<? AND digest<>''
            AND (repository,tag)>(?,?) ORDER BY repository,tag LIMIT 100`, []any{id, started, last.repository, last.tag}, func(rows *sql.Rows) error {
			key := tagKey{registry: id}
			if err := rows.Scan(&key.repository, &key.tag); err != nil {
				return err
			}
			keys = append(keys, key)
			return nil
		}); err != nil {
			return storage
		}
		if len(keys) == 0 {
			return nil
		}
		for _, key := range keys {
			job, cancel := context.WithTimeout(ctx, s.cfg.Workers.TaskTimeout)
			err := s.queueObservation(job, key, false)
			cancel()
			if err != nil && !errors.Is(err, sourceMissing) {
				return err
			}
			last = key
		}
	}
}

func (s *Service) probe(ctx context.Context, key tagKey, obs observation) error {
	if len(obs.matches) == 0 {
		return nil
	}
	var round int
	var state string
	args := []any{key.registry, key.repository, key.tag, obs.generation, s.revision}
	if err := s.db.QueryRowContext(ctx, `SELECT round,state FROM batches WHERE source=? AND repository=? AND tag=? AND generation=? AND revision=? ORDER BY round DESC LIMIT 1`, args...).Scan(&round, &state); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return storage
	}
	if state == "pending" || state == "running" {
		return nil
	}
	var repair []config.Match
	var probeErr error
	for _, m := range obs.matches {
		var cooldown, until int64
		if err := s.db.QueryRowContext(ctx, `SELECT cooldown_until,unknown_until FROM destinations WHERE target=? AND repository=? AND tag=?`, m.Target, m.Repository, key.tag).Scan(&cooldown, &until); err != nil {
			return storage
		}
		if max(cooldown, until) > now() {
			continue
		}
		dst := s.targets[m.Target]
		if dst == nil {
			continue
		}
		tr, err := dst.reference(m.Repository, key.tag)
		if err != nil {
			return err
		}
		dig, err := dst.head(ctx, tr)
		if err == nil && dig == obs.digest {
			err = dst.verify(ctx, tr.SetDigest(dig))
		}
		if errors.Is(err, missing) || errors.Is(err, mismatch) || (err == nil && dig != obs.digest) {
			repair = append(repair, m)
		} else if err != nil {
			probeErr = err
			f := problem(err)
			if !f.retry {
				if err := execute(ctx, s.db, `UPDATE destinations SET cooldown_until=? WHERE target=? AND repository=? AND tag=? AND generation=? AND revision=?`,
					time.Now().Add(time.Hour).UnixMilli(), m.Target, m.Repository, key.tag, obs.generation, s.revision); err != nil {
					return storage
				}
			}
		} else {
			var failed bool
			if err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT t.state='failed' FROM target_tasks t JOIN batches b ON b.id=t.batch_id
                WHERE b.source=? AND b.repository=? AND b.tag=? AND b.generation=? AND b.revision=? AND t.target=? AND t.repository=?
                ORDER BY b.round DESC LIMIT 1),0)`, key.registry, key.repository, key.tag, obs.generation, s.revision, m.Target, m.Repository).Scan(&failed); err != nil {
				return storage
			}
			if failed {
				repair = append(repair, m)
			}
		}
	}
	if len(repair) == 0 {
		return probeErr
	}
	if err := transaction(ctx, s.db, func(tx *sql.Tx) error {
		var batch int64
		err := tx.QueryRowContext(ctx, `INSERT INTO batches(source,repository,tag,generation,revision,digest,round,created_at)
			SELECT ?,?,?,?,?,?,?,?
			WHERE EXISTS(SELECT 1 FROM source_tags WHERE source=? AND repository=? AND tag=? AND generation=? AND digest=?)
			AND NOT EXISTS(SELECT 1 FROM batches WHERE source=? AND repository=? AND tag=? AND generation=? AND revision=? AND (round>? OR state IN ('pending','running')))
			ON CONFLICT(source,repository,tag,generation,revision,round) DO NOTHING RETURNING id`,
			key.registry, key.repository, key.tag, obs.generation, s.revision, obs.digest, round+1, now(),
			key.registry, key.repository, key.tag, obs.generation, obs.digest, key.registry, key.repository, key.tag, obs.generation, s.revision, round).Scan(&batch)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return insertTasks(ctx, tx, batch, repair)
	}); err != nil {
		return storage
	}
	return probeErr
}

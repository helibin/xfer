package service

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

const batchRetryCooldown = 5 * time.Second

type retryPlan struct {
	digest     string
	generation int64
	round      int
	child      *int64
	matches    []config.Match
	eligible   []config.Match
}

func (s *Service) RetryBatch(ctx context.Context, id int64) (model.RetryResult, error) {
	var result model.RetryResult
	var key tagKey
	var child *int64
	err := s.db.QueryRowContext(ctx, `SELECT b.source,b.repository,b.tag,`+directRetry+` FROM batches b WHERE b.id=?`, id).
		Scan(&key.registry, &key.repository, &key.tag, &child)
	if errors.Is(err, sql.ErrNoRows) {
		return result, model.ErrNotFound
	}
	if err != nil {
		return result, err
	}
	if child != nil {
		result.Batch, err = s.Batch(ctx, *child)
		return result, err
	}
	unlock, err := s.sourceKeys.lock(ctx, key)
	if err != nil {
		return result, err
	}
	defer unlock()
	var plan retryPlan
	err = transaction(ctx, s.db, func(tx *sql.Tx) error {
		var err error
		plan, err = s.planRetry(ctx, tx, key, id)
		if err == nil && plan.child != nil {
			result.Batch, err = batchByID(ctx, tx, *plan.child)
		}
		return err
	})
	if err != nil || plan.child != nil {
		return result, err
	}

	src := s.sources[key.registry]
	rf, err := src.reference(key.repository, key.tag)
	if err != nil {
		return result, model.ErrPolicyChanged
	}
	digest, err := src.head(ctx, rf)
	gone := errors.Is(err, missing)
	if err != nil && !gone {
		return result, model.ErrSourceUnavailable
	}
	if gone || digest != plan.digest {
		_, err := s.recordObservation(ctx, key, digest, plan.matches, gone)
		if err != nil && !errors.Is(err, sourceMissing) && !errors.Is(err, collision) {
			return result, err
		}
		return result, model.ErrSourceChanged
	}

	err = transaction(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := s.planRetry(ctx, tx, key, id)
		if err != nil {
			return err
		}
		if plan.child != nil {
			result.Batch, err = batchByID(ctx, tx, *plan.child)
			return err
		}
		var batch int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO batches(source,repository,tag,digest,generation,revision,round,recovery_of,created_at)
			VALUES(?,?,?,?,?,?,?,?,?) RETURNING id`, key.registry, key.repository, key.tag, plan.digest, plan.generation, s.revision, plan.round, id, now()).Scan(&batch); err != nil {
			return err
		}
		if err := insertTasks(ctx, tx, batch, plan.eligible); err != nil {
			return err
		}
		result.Batch, err = batchByID(ctx, tx, batch)
		result.Created = err == nil
		return err
	})
	if err != nil {
		return model.RetryResult{}, err
	}
	return result, nil
}

func (s *Service) planRetry(ctx context.Context, tx *sql.Tx, key tagKey, id int64) (retryPlan, error) {
	var plan retryPlan
	var revision, state, observedDigest string
	var observedGeneration int64
	var finished sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT b.generation,b.revision,b.digest,b.state,b.finished_at,st.generation,st.digest,`+directRetry+`
		FROM batches b JOIN source_tags st USING(source,repository,tag) WHERE b.id=?`, id).
		Scan(&plan.generation, &revision, &plan.digest, &state, &finished, &observedGeneration, &observedDigest, &plan.child)
	if errors.Is(err, sql.ErrNoRows) {
		return plan, model.ErrNotFound
	}
	if err != nil || plan.child != nil {
		return plan, err
	}
	if !finished.Valid || (state != "failed" && state != "partial_failed") {
		return plan, model.ErrBatchNotRetryable
	}
	if plan.generation != observedGeneration || plan.digest != observedDigest {
		return plan, model.ErrSourceChanged
	}
	if revision != s.revision || s.sources[key.registry] == nil {
		return plan, model.ErrPolicyChanged
	}
	plan.matches, err = config.Matches(s.cfg, key.registry, key.repository, key.tag)
	if err != nil || len(plan.matches) == 0 {
		return plan, model.ErrPolicyChanged
	}
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT max(round)+1,max(state IN ('pending','running')) FROM batches
		WHERE source=? AND repository=? AND tag=? AND generation=? AND revision=?`,
		key.registry, key.repository, key.tag, plan.generation, revision).Scan(&plan.round, &active); err != nil {
		return plan, err
	}
	if active {
		return plan, model.ErrBatchNotRetryable
	}
	// A newer batch can cover only a subset of targets, so test freshness per destination.
	err = query(ctx, tx, `SELECT t.target,t.repository FROM target_tasks t JOIN batches b ON b.id=t.batch_id
		JOIN destinations d ON d.target=t.target AND d.repository=t.repository AND d.tag=b.tag
		WHERE b.id=? AND t.state='failed' AND t.error<>'destination_ownership_conflict'
		AND d.source=b.source AND d.source_repository=b.repository AND d.generation=b.generation AND d.revision=b.revision
		AND d.digest=b.digest AND d.conflict_revision<>b.revision AND NOT EXISTS (
			SELECT 1 FROM batches newer JOIN target_tasks next ON next.batch_id=newer.id
			WHERE newer.source=b.source AND newer.repository=b.repository AND newer.tag=b.tag AND newer.generation=b.generation
			AND newer.revision=b.revision AND newer.round>b.round AND next.target=t.target AND next.repository=t.repository
		) ORDER BY t.id`, []any{id}, func(rows *sql.Rows) error {
		var target, repo string
		if err := rows.Scan(&target, &repo); err != nil {
			return err
		}
		i := slices.IndexFunc(plan.matches, func(m config.Match) bool { return m.Target == target && m.Repository == repo })
		if i >= 0 && s.targets[target] != nil {
			plan.eligible = append(plan.eligible, plan.matches[i])
		}
		return nil
	})
	if err != nil {
		return plan, err
	}
	if len(plan.eligible) == 0 {
		return plan, model.ErrBatchNotRetryable
	}
	if finished.Int64+batchRetryCooldown.Milliseconds() > now() {
		return plan, model.ErrRetryTooSoon
	}
	return plan, nil
}

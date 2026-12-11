package service

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
	"registry-sync/internal/notify"
)

func (s *Service) finishBatch(ctx context.Context, tx *sql.Tx, batch int64) error {
	var total, success, failed, superseded, canceled int
	if err := tx.QueryRowContext(ctx, `SELECT count(*),sum(state IN ('succeeded','skipped')),sum(state='failed'),sum(state='superseded'),sum(state='canceled')
		FROM target_tasks WHERE batch_id=?`, batch).Scan(&total, &success, &failed, &superseded, &canceled); err != nil {
		return err
	}
	if total != success+failed+superseded+canceled {
		return nil
	}
	state := "succeeded"
	switch {
	case superseded > 0:
		state = "superseded"
	case failed > 0 && success > 0:
		state = "partial_failed"
	case failed > 0:
		state = "failed"
	case canceled > 0:
		state = "canceled"
	}
	if err := execute(ctx, tx, `UPDATE batches SET state=?,finished_at=? WHERE id=?`, state, now(), batch); err != nil {
		return err
	}
	if err := s.settleChannelFailures(ctx, tx, batch); err != nil {
		return err
	}
	return execute(ctx, tx, `INSERT INTO notifications(batch_id,channel)
		SELECT DISTINCT t.batch_id,c.channel FROM target_tasks t JOIN task_channels c ON t.id=c.task_id
		WHERE t.batch_id=? AND t.state IN ('succeeded','skipped','failed') ON CONFLICT(batch_id,channel) DO NOTHING`, batch)
}

// settleChannelFailures keeps each failed destination associated with its channel until all of that channel's targets are current.
func (s *Service) settleChannelFailures(ctx context.Context, tx *sql.Tx, batch int64) error {
	var key tagKey
	var generation int64
	var revision string
	var current bool
	if err := tx.QueryRowContext(ctx, `SELECT b.source,b.repository,b.tag,b.generation,b.revision,s.generation=b.generation
        FROM batches b JOIN source_tags s USING(source,repository,tag) WHERE b.id=?`, batch).
		Scan(&key.registry, &key.repository, &key.tag, &generation, &revision, &current); err != nil {
		return err
	}
	if !current || revision != s.revision {
		return nil
	}
	if err := execute(ctx, tx, `INSERT INTO channel_failures(channel,task_id)
        SELECT c.channel,t.id FROM target_tasks t JOIN task_channels c ON c.task_id=t.id
        WHERE t.batch_id=? AND t.state='failed' ON CONFLICT(channel,task_id) DO NOTHING`, batch); err != nil {
		return err
	}
	matches, err := config.Matches(s.cfg, key.registry, key.repository, key.tag)
	if err != nil {
		return nil
	}
	var channels []string
	if err := query(ctx, tx, `SELECT DISTINCT c.channel FROM task_channels c JOIN target_tasks t ON t.id=c.task_id
        WHERE t.batch_id=? AND t.state IN ('succeeded','skipped')`, []any{batch}, func(rows *sql.Rows) error {
		var channel string
		if err := rows.Scan(&channel); err != nil {
			return err
		}
		channels = append(channels, channel)
		return nil
	}); err != nil {
		return err
	}
	for _, channel := range channels {
		available := true
		for _, m := range matches {
			if !slices.Contains(m.Channels, channel) {
				continue
			}
			var successful bool
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT t.state IN ('succeeded','skipped')
                FROM target_tasks t JOIN batches b ON b.id=t.batch_id
                WHERE b.source=? AND b.repository=? AND b.tag=? AND b.generation=? AND b.revision=?
                AND t.target=? AND t.repository=? ORDER BY b.round DESC LIMIT 1),0)`,
				key.registry, key.repository, key.tag, generation, revision, m.Target, m.Repository).Scan(&successful); err != nil {
				return err
			}
			if !successful {
				available = false
				break
			}
		}
		if !available {
			continue
		}
		for _, m := range matches {
			if !slices.Contains(m.Channels, channel) {
				continue
			}
			if err := execute(ctx, tx, `UPDATE channel_failures SET recovered_by=? WHERE channel=? AND recovered_by IS NULL AND task_id IN (
                SELECT t.id FROM target_tasks t JOIN batches b ON b.id=t.batch_id WHERE b.source=? AND b.repository=? AND b.tag=?
                AND t.target=? AND t.repository=? AND b.id<?)`, batch, channel, key.registry, key.repository, key.tag, m.Target, m.Repository, batch); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) notificationStep(ctx context.Context) (bool, error) {
	var id, batch int64
	var channel string
	var attempt int
	err := s.db.QueryRowContext(ctx, `UPDATE notifications SET state='sending',attempts=attempts+1 WHERE id=(
		SELECT id FROM notifications WHERE state IN ('pending','retry_wait') AND next_at<=? ORDER BY next_at,id LIMIT 1)
		RETURNING id,batch_id,channel,attempts`, now()).Scan(&id, &batch, &channel, &attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	job, cancel := context.WithTimeout(ctx, min(s.cfg.Workers.TaskTimeout, 30*time.Second))
	defer cancel()
	notice, err := s.notification(job, batch, channel)
	if err != nil {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		next := s.retry(attempt, 0)
		return true, settle(ctx, func() error {
			return execute(ctx, s.db, `UPDATE notifications SET state='retry_wait',attempts=attempts-1,next_at=?,error=? WHERE id=?`, next, storage.code, id)
		})
	}
	state, code, next := "sent", "", int64(0)
	if notice == nil || s.sender == nil {
		state = "canceled"
	} else if err := s.sender(job, channel, *notice); err != nil {
		state, code = "dead", "notification_failed"
		switch err.Error() {
		case "notification_too_large", "notification_request_invalid", "notification_channel_unavailable", "notification_http_error":
			code = err.Error()
		default:
			if attempt < s.cfg.Workers.MaxAttempts {
				state, next = "retry_wait", s.retry(attempt, 0)
			}
		}
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	return true, settle(ctx, func() error {
		return execute(ctx, s.db, `UPDATE notifications SET state=?,next_at=?,error=? WHERE id=?`, state, next, code, id)
	})
}

func (s *Service) notification(ctx context.Context, id int64, channel string) (*model.Notification, error) {
	if !slices.ContainsFunc(s.cfg.Channels, func(ch config.Channel) bool { return ch.ID == channel }) {
		return nil, nil
	}
	var key tagKey
	var digest string
	var revision string
	var created, finished sql.NullInt64
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT source,repository,tag,digest,revision,created_at,finished_at,
        (SELECT count(*) FROM target_tasks WHERE batch_id=batches.id) FROM batches WHERE id=?`, id).
		Scan(&key.registry, &key.repository, &key.tag, &digest, &revision, &created, &finished, &total); err != nil {
		return nil, err
	}
	matches, err := config.Matches(s.cfg, key.registry, key.repository, key.tag)
	if err != nil {
		return nil, nil
	}
	n := &model.Notification{BatchID: id, Digest: digest, Source: model.NoticeRegistry{ID: key.registry}, Image: key.repository + ":" + key.tag}
	for _, source := range s.cfg.Sources {
		if source.ID == key.registry && revision == s.revision {
			n.Source = model.NoticeRegistry{ID: source.ID, Host: source.Host}
			n.Image = source.Host + "/" + key.repository + ":" + key.tag
		}
	}
	if n.Image == "" {
		return nil, nil
	}
	if finished.Valid && finished.Int64 > 0 {
		instant := time.UnixMilli(finished.Int64).UTC()
		n.FinishedAt = &instant
	}
	var success, failed, skipped, conflicts int
	var canceled bool
	err = query(ctx, s.db, `SELECT t.target,t.repository,t.state,t.error,t.attempts,t.first_started_at,t.finished_at,
		st.generation=b.generation AND
		(COALESCE(d.source=b.source AND d.source_repository=b.repository AND d.generation=b.generation AND d.revision=b.revision,0)
            OR t.error='destination_ownership_conflict')
        AND NOT (t.state='failed' AND EXISTS (
            SELECT 1 FROM batches newer JOIN target_tasks next ON next.batch_id=newer.id
            WHERE newer.source=b.source AND newer.repository=b.repository AND newer.tag=b.tag AND newer.generation=b.generation
            AND newer.revision=b.revision AND newer.round>b.round AND next.target=t.target AND next.repository=t.repository
            AND next.state IN ('succeeded','skipped')
        ))
		FROM target_tasks t JOIN task_channels c ON c.task_id=t.id JOIN batches b ON b.id=t.batch_id
        JOIN source_tags st ON st.source=b.source AND st.repository=b.repository AND st.tag=b.tag
		LEFT JOIN destinations d ON d.target=t.target AND d.repository=t.repository AND d.tag=b.tag
		WHERE t.batch_id=? AND c.channel=? ORDER BY t.target,t.repository`, []any{id, channel}, func(rows *sql.Rows) error {
		var target, repo, state, code string
		var current bool
		var attempts int
		var started, finished sql.NullInt64
		if err := rows.Scan(&target, &repo, &state, &code, &attempts, &started, &finished, &current); err != nil {
			return err
		}
		if !slices.ContainsFunc(matches, func(m config.Match) bool {
			return m.Target == target && m.Repository == repo && slices.Contains(m.Channels, channel)
		}) {
			return nil
		}
		if state == "superseded" || state == "canceled" || !current {
			canceled = true
			return nil
		}
		t := model.NoticeTarget{Registry: model.NoticeRegistry{ID: target}, Image: repo + ":" + key.tag, State: state, Attempts: attempts, Duration: noticeDuration(started, finished)}
		for _, dst := range s.cfg.Targets {
			if dst.ID == target && revision == s.revision {
				t.Registry = model.NoticeRegistry{ID: dst.ID, Host: dst.Host}
				t.Image = dst.Host + "/" + repo + ":" + key.tag
			}
		}
		if t.Image == "" {
			canceled = true
			return nil
		}
		switch state {
		case "succeeded", "skipped":
			success++
			if state == "skipped" {
				skipped++
			}
		case "failed":
			failed++
			t.ErrorCode = notify.SafeErrorCode(code)
			if code == "destination_ownership_conflict" {
				conflicts++
				t.State = "conflict"
			}
		default:
			canceled = true
			return nil
		}
		n.Targets = append(n.Targets, t)
		return nil
	})
	if err != nil || len(n.Targets) == 0 || (failed == 0 && canceled) {
		return nil, err
	}
	n.State = "succeeded"
	if failed > 0 {
		n.State = "failed"
		if success > 0 {
			n.State = "partial_failed"
		}
		if conflicts > 0 {
			n.State = "conflict"
		}
	} else {
		var originals []int64
		err := query(ctx, s.db, `SELECT t.target,t.repository,t.batch_id,b.digest FROM channel_failures f JOIN target_tasks t ON t.id=f.task_id JOIN batches b ON b.id=t.batch_id
            WHERE f.recovered_by=? AND f.channel=? ORDER BY t.batch_id`, []any{id, channel}, func(rows *sql.Rows) error {
			var target, repo string
			var original int64
			var originalDigest string
			if err := rows.Scan(&target, &repo, &original, &originalDigest); err != nil {
				return err
			}
			if slices.ContainsFunc(matches, func(m config.Match) bool {
				return m.Target == target && m.Repository == repo && slices.Contains(m.Channels, channel)
			}) {
				originals = append(originals, original)
				n.RecoveredChanged = n.RecoveredChanged || originalDigest != digest
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(originals) != 0 {
			n.State = "recovered"
			n.RecoveredBatches = slices.Compact(originals)
		}
	}
	if skipped == len(n.Targets) && n.State != "recovered" {
		return nil, nil
	}
	if len(n.Targets) == total {
		n.Duration = noticeDuration(created, finished)
	}
	return n, nil
}

func noticeDuration(start, finish sql.NullInt64) *time.Duration {
	if !start.Valid || !finish.Valid || start.Int64 <= 0 || finish.Int64 < start.Int64 {
		return nil
	}
	d := time.Duration(finish.Int64-start.Int64) * time.Millisecond
	return &d
}

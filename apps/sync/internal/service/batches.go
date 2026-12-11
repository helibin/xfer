package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"registry-sync/internal/model"
)

const directRetry = `(SELECT child.id FROM batches child
	WHERE child.source=b.source AND child.repository=b.repository AND child.tag=b.tag
	AND child.generation=b.generation AND child.revision=b.revision AND child.recovery_of=b.id
	ORDER BY child.round LIMIT 1)`

const selectBatch = `SELECT b.id,b.source,b.repository,b.tag,b.digest,b.state,b.created_at,b.finished_at,b.recovery_of,` + directRetry + ` FROM batches b`

func scanBatch(row interface{ Scan(...any) error }) (model.Batch, error) {
	b := model.Batch{Tasks: []model.Task{}}
	var created int64
	var finished sql.NullInt64
	err := row.Scan(&b.ID, &b.Source, &b.Repository, &b.Tag, &b.Digest, &b.State, &created, &finished, &b.RetryOf, &b.RetryBatchID)
	if err != nil {
		return b, err
	}
	b.CreatedAt = time.UnixMilli(created).UTC()
	if finished.Valid {
		t := time.UnixMilli(finished.Int64).UTC()
		b.FinishedAt = &t
	}
	return b, nil
}

func (s *Service) Batch(ctx context.Context, id int64) (model.Batch, error) {
	var b model.Batch
	err := transaction(ctx, s.db, func(tx *sql.Tx) error {
		var err error
		b, err = batchByID(ctx, tx, id)
		return err
	})
	return b, err
}

func batchByID(ctx context.Context, tx *sql.Tx, id int64) (model.Batch, error) {
	b, err := scanBatch(tx.QueryRowContext(ctx, selectBatch+` WHERE b.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return b, model.ErrNotFound
	}
	if err == nil {
		err = loadBatchTasks(ctx, tx, &b)
	}
	return b, err
}

func (s *Service) Batches(ctx context.Context, filter model.BatchFilter) (model.BatchPage, error) {
	limit := min(filter.Limit, 100)
	if limit <= 0 {
		limit = 20
	}
	page := model.BatchPage{Items: []model.Batch{}}
	var predicates []string
	var args []any
	if filter.BeforeID > 0 {
		predicates = append(predicates, `b.id<?`)
		args = append(args, filter.BeforeID)
	}
	for _, f := range []struct{ condition, value string }{
		{`b.source=?`, filter.Source}, {`b.repository=?`, filter.Repository}, {`b.tag=?`, filter.Tag}, {`b.state=?`, filter.State},
		{`EXISTS(SELECT 1 FROM target_tasks t WHERE t.batch_id=b.id AND t.target=?)`, filter.Target},
	} {
		if f.value != "" {
			predicates = append(predicates, f.condition)
			args = append(args, f.value)
		}
	}
	statement := selectBatch
	if len(predicates) != 0 {
		statement += ` WHERE ` + strings.Join(predicates, ` AND `)
	}
	statement += ` ORDER BY b.id DESC LIMIT ?`
	err := transaction(ctx, s.db, func(tx *sql.Tx) error {
		if err := query(ctx, tx, statement, append(args, limit+1), func(rows *sql.Rows) error {
			b, err := scanBatch(rows)
			if err == nil {
				page.Items = append(page.Items, b)
			}
			return err
		}); err != nil {
			return err
		}
		if len(page.Items) > limit {
			page.Items = page.Items[:limit]
			page.NextBeforeID = page.Items[limit-1].ID
		}
		for i := range page.Items {
			if err := loadBatchTasks(ctx, tx, &page.Items[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return page, err
}

func loadBatchTasks(ctx context.Context, tx *sql.Tx, b *model.Batch) error {
	return query(ctx, tx, `SELECT id,target,repository,state,error,attempts FROM target_tasks WHERE batch_id=? ORDER BY id`, []any{b.ID}, func(rows *sql.Rows) error {
		var t model.Task
		if err := rows.Scan(&t.ID, &t.Target, &t.Repository, &t.State, &t.Error, &t.Attempts); err != nil {
			return err
		}
		b.Tasks = append(b.Tasks, t)
		return nil
	})
}

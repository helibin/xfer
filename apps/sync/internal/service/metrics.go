package service

import (
	"context"
	"database/sql"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	queueDepth       = prometheus.NewDesc("registry_sync_queue_depth", "Persisted nonterminal jobs by queue and state.", []string{"queue", "state"}, nil)
	oldestWait       = prometheus.NewDesc("registry_sync_queue_oldest_wait_seconds", "Age of the oldest pending or retrying job.", []string{"queue"}, nil)
	retries          = prometheus.NewDesc("registry_sync_queue_retries_total", "Persisted attempts beyond the first attempt.", []string{"queue"}, nil)
	syncResults      = prometheus.NewDesc("registry_sync_task_results_total", "Persisted terminal mirror tasks.", []string{"target", "state", "error_code"}, nil)
	notifyResults    = prometheus.NewDesc("registry_sync_notification_results_total", "Persisted terminal deliveries.", []string{"channel", "state"}, nil)
	reconcileSuccess = prometheus.NewDesc("registry_sync_reconcile_last_success_timestamp_seconds", "Most recent successful scan by configured source.", []string{"source"}, nil)
)

func (s *Service) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{queueDepth, oldestWait, retries, syncResults, notifyResults, reconcileSuccess} {
		ch <- d
	}
	s.syncDuration.Describe(ch)
	s.dbErrors.Describe(ch)
}

func (s *Service) Collect(ch chan<- prometheus.Metric) {
	s.syncDuration.Collect(ch)
	s.dbErrors.Collect(ch)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := s.collectQueue(ctx, ch)
	if err != nil {
		s.dbErrors.Inc()
	}
}

func (s *Service) collectQueue(ctx context.Context, ch chan<- prometheus.Metric) error {
	gauge := func(d *prometheus.Desc, n float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, n, labels...)
	}
	counter := func(d *prometheus.Desc, n float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.CounterValue, n, labels...)
	}
	for _, q := range []struct {
		name, from, created string
		states              []string
	}{
		{"events", "events q", "q.created_at", []string{"pending", "retry_wait", "processing"}},
		{"target_tasks", "target_tasks q JOIN batches b ON b.id=q.batch_id", "b.created_at", []string{"pending", "retry_wait", "copying", "publishing"}},
		{"notifications", "notifications q JOIN batches b ON b.id=q.batch_id", "b.finished_at", []string{"pending", "retry_wait", "sending"}},
	} {
		counts := make(map[string]float64, len(q.states))
		if err := query(ctx, s.db, `SELECT q.state,count(*) FROM `+q.from+` WHERE q.state IN ('pending','retry_wait','processing','copying','publishing','sending') GROUP BY q.state`, nil, func(rows *sql.Rows) error {
			var state string
			var count float64
			if err := rows.Scan(&state, &count); err != nil {
				return err
			}
			counts[state] = count
			return nil
		}); err != nil {
			return err
		}
		for _, state := range q.states {
			gauge(queueDepth, counts[state], q.name, state)
		}
		var retryCount, first float64
		if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(sum(max(0,q.attempts-1)),0),COALESCE(min(CASE WHEN q.state IN ('pending','retry_wait') THEN `+q.created+` END),?) FROM `+q.from, now()).Scan(&retryCount, &first); err != nil {
			return err
		}
		counter(retries, retryCount, q.name)
		gauge(oldestWait, max(0, (float64(now())-first)/1000), q.name)
	}
	if err := query(ctx, s.db, `SELECT target,state,error,count(*) FROM target_tasks WHERE state IN ('succeeded','skipped','failed','superseded','canceled') GROUP BY target,state,error`, nil, func(rows *sql.Rows) error {
		var target, state, code string
		var count float64
		if err := rows.Scan(&target, &state, &code, &count); err != nil {
			return err
		}
		if s.targets[target] != nil {
			counter(syncResults, count, target, state, code)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, channel := range s.cfg.Channels {
		if err := query(ctx, s.db, `SELECT state,count(*) FROM notifications WHERE channel=? AND state IN ('sent','dead','canceled') GROUP BY state`, []any{channel.ID}, func(rows *sql.Rows) error {
			var state string
			var count float64
			if err := rows.Scan(&state, &count); err != nil {
				return err
			}
			counter(notifyResults, count, channel.ID, state)
			return nil
		}); err != nil {
			return err
		}
	}
	for source := range s.sources {
		var stamp float64
		if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(max(finished_at),0) FROM reconcile_runs WHERE source=? AND state='succeeded'`, source).Scan(&stamp); err != nil {
			return err
		}
		gauge(reconcileSuccess, stamp/1000, source)
	}
	return nil
}

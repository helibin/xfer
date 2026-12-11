package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	_ "modernc.org/sqlite"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

//go:embed 001.sql
var initialSchema string

//go:embed 002.sql
var channelFailureSchema string

//go:embed 003.sql
var notificationTimingSchema string

//go:embed 004.sql
var eventProviderSchema string

var migrations = []string{initialSchema, channelFailureSchema, notificationTimingSchema, eventProviderSchema}

var (
	errNotReady = errors.New("scheduler_unavailable")
	errSchema   = errors.New("unsupported_database_schema")
)

type Service struct {
	db                     *sql.DB
	lock                   *os.File
	cfg                    *config.Config
	revision               string
	logger                 *slog.Logger
	sender                 model.Sender
	sources                map[string]*registry
	targets                map[string]*registry
	ready                  atomic.Bool
	sourceKeys, targetKeys keyedLocks
	syncDuration           *prometheus.HistogramVec
	dbErrors               prometheus.Counter
}

var _ model.Backend = (*Service)(nil)

// Migrate applies or checks the embedded schema while no scheduler owns the data directory.
func Migrate(ctx context.Context, path string) error {
	db, lock, err := openDB(ctx, path, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	defer db.Close()
	if err := migrateSchema(ctx, db); err != nil {
		return storageFailure(err, "cannot initialize or upgrade database schema")
	}
	return nil
}

func migrateSchema(ctx context.Context, db *sql.DB) error {
	return transaction(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY, checksum TEXT NOT NULL, applied_at INTEGER NOT NULL)`); err != nil {
			return err
		}
		current, err := schemaVersion(ctx, tx)
		if err != nil {
			return err
		}
		for i := current; i < len(migrations); i++ {
			if err := execute(ctx, tx, migrations[i]); err != nil {
				return err
			}
			if err := execute(ctx, tx, `INSERT INTO schema_migrations VALUES(?,?,?)`, i+1, checksum(migrations[i]), now()); err != nil {
				return err
			}
		}
		return nil
	})
}

func Open(ctx context.Context, cfg *config.Config, sender model.Sender, logger *slog.Logger) (*Service, error) {
	db, lock, err := openDB(ctx, cfg.Storage.Path, true)
	if err != nil {
		return nil, err
	}
	s := &Service{db: db, lock: lock, cfg: cfg, sender: sender, revision: config.Revision(cfg),
		logger: logger, sources: make(map[string]*registry), targets: make(map[string]*registry)}
	s.syncDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "registry_sync_task_attempt_seconds", Help: "Duration of each target task attempt.", Buckets: []float64{0.1, 0.5, 1, 2, 5, 15, 30, 60, 120, 300, 900, 1800}}, []string{"target"})
	s.dbErrors = prometheus.NewCounter(prometheus.CounterOpts{Name: "registry_sync_database_errors_total", Help: "Number of scheduler or metrics collection database errors."})
	if s.logger == nil {
		s.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	// Hold the directory lock continuously through migration and serving.
	if err := migrateSchema(ctx, db); err != nil {
		s.Close()
		return nil, storageFailure(err, "cannot initialize or upgrade database schema")
	}
	for _, source := range cfg.Sources {
		s.sources[source.ID], err = newRegistry(source.Registry, cfg.Workers.TaskTimeout)
		if err != nil {
			s.Close()
			return nil, fmt.Errorf("source %s: %w", source.ID, err)
		}
	}
	for _, target := range cfg.Targets {
		s.targets[target.ID], err = newRegistry(target.Registry, cfg.Workers.TaskTimeout)
		if err != nil {
			s.Close()
			return nil, fmt.Errorf("target %s: %w", target.ID, err)
		}
	}
	if err := transaction(ctx, db, func(tx *sql.Tx) error {
		return execute(ctx, tx,
			`UPDATE events SET state='retry_wait', attempts=max(0,attempts-1) WHERE state='processing';
			UPDATE target_tasks SET state='retry_wait', attempts=max(0,attempts-1) WHERE state IN ('copying','publishing');
			UPDATE notifications SET state='retry_wait', attempts=max(0,attempts-1) WHERE state='sending';
			UPDATE reconcile_runs SET state='failed', error='interrupted', finished_at=? WHERE state='running'`, now())
	}); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func openDB(ctx context.Context, name string, create bool) (*sql.DB, *os.File, error) {
	path, err := filepath.Abs(name)
	if err != nil {
		return nil, nil, storageFailure(err, "cannot resolve database path")
	}
	dir := filepath.Dir(path)
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, nil, storageFailure(err, "cannot create data directory")
		}
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".registry-sync.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, storageFailure(err, "cannot open data directory lock")
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, nil, storageFailure(err, "cannot lock data directory")
	}
	if create {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			lock.Close()
			return nil, nil, storageFailure(err, "cannot create or open database file")
		}
		f.Close()
	}
	dsn := url.URL{Scheme: "file", Path: path,
		RawQuery: "mode=rw&_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(FULL)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err == nil {
		db.SetMaxOpenConns(1)
		err = db.PingContext(ctx)
	}
	if err != nil {
		if db != nil {
			db.Close()
		}
		lock.Close()
		return nil, nil, storageFailure(err, "cannot open database; check file integrity and filesystem access")
	}
	return db, lock, nil
}

func checksum(sql string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(sql))) }

func schemaVersion(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (int, error) {
	current := 0
	err := query(ctx, db, `SELECT version,checksum FROM schema_migrations ORDER BY version`, nil, func(rows *sql.Rows) error {
		var version int
		var sum string
		if err := rows.Scan(&version, &sum); err != nil {
			return err
		}
		if version != current+1 || version > len(migrations) || sum != checksum(migrations[current]) {
			return errSchema
		}
		current = version
		return nil
	})
	return current, err
}

func (s *Service) Close() error {
	s.ready.Store(false)
	for _, rr := range []map[string]*registry{s.sources, s.targets} {
		for _, r := range rr {
			if r != nil {
				r.transport.CloseIdleConnections()
			}
		}
	}
	return errors.Join(s.db.Close(), s.lock.Close())
}

func (s *Service) Ready(ctx context.Context) error {
	if !s.ready.Load() {
		return errNotReady
	}
	return s.db.PingContext(ctx)
}

func (s *Service) Submit(ctx context.Context, e model.Event) (bool, error) {
	// Legacy internal callers predate the provider field.
	if e.Provider == "" {
		e.Provider = config.SourceZot
		if e.Type == model.HarborDefaultPush || e.Type == model.HarborCloudPush {
			e.Provider = config.SourceHarbor
		}
	}
	var duplicate bool
	err := transaction(ctx, s.db, func(tx *sql.Tx) error {
		state := "ignored"
		for _, source := range s.cfg.Sources {
			if source.ID != e.SourceID {
				continue
			}
			for _, provider := range source.EventProviders() {
				push := e.Type == provider.EventTypePrefix+".image.updated"
				if provider.Type == config.SourceHarbor {
					push = e.Type == model.HarborDefaultPush || e.Type == model.HarborCloudPush
				}
				if provider.Type == e.Provider && push {
					state = "pending"
				}
			}
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO events(source,provider,ce_source,ce_id,type,repository,reference,digest,hash,state,created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(source,provider,ce_source,ce_id) DO NOTHING`,
			e.SourceID, e.Provider, e.Source, e.ID, e.Type, e.Repository, e.Reference, e.Digest, e.Hash, state, now())
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil || n != 0 {
			return err
		}
		var hash string
		if err := tx.QueryRowContext(ctx, `SELECT hash FROM events WHERE source=? AND provider=? AND ce_source=? AND ce_id=?`, e.SourceID, e.Provider, e.Source, e.ID).Scan(&hash); err != nil {
			return err
		}
		if hash != e.Hash {
			return model.ErrConflict
		}
		duplicate = true
		return nil
	})
	return duplicate, err
}

func now() int64 { return time.Now().UnixMilli() }

func transaction(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func execute(ctx context.Context, db executor, statement string, args ...any) error {
	_, err := db.ExecContext(ctx, statement, args...)
	return err
}

func query(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, statement string, args []any, read func(*sql.Rows) error) error {
	rows, err := db.QueryContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := read(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Service) retry(attempt int, after time.Duration) int64 {
	cap := s.cfg.Workers.RetryMax
	d := min(cap, s.cfg.Workers.RetryBase)
	for i := 1; i < attempt && d < cap; i++ {
		d += min(d, cap-d)
	}
	if d > 0 {
		d = rand.N(d)
	}
	return time.Now().Add(max(d, min(cap, after))).UnixMilli()
}

type tagKey struct{ registry, repository, tag string }

type keyedLocks struct {
	mu    sync.Mutex
	locks map[tagKey]*lockEntry
}

type lockEntry struct {
	waiters int
	gate    chan struct{}
}

func (k *keyedLocks) lock(ctx context.Context, key tagKey) (func(), error) {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = make(map[tagKey]*lockEntry)
	}
	e := k.locks[key]
	if e == nil {
		e = &lockEntry{gate: make(chan struct{}, 1)}
		k.locks[key] = e
	}
	e.waiters++
	k.mu.Unlock()
	release := func(held bool) {
		k.mu.Lock()
		defer k.mu.Unlock()
		if held {
			<-e.gate
		}
		e.waiters--
		if e.waiters == 0 {
			delete(k.locks, key)
		}
	}
	select {
	case e.gate <- struct{}{}:
		return func() { release(true) }, nil
	case <-ctx.Done():
		release(false)
		return nil, ctx.Err()
	}
}

// settle retries only the local write after an operation has completed.
func settle(ctx context.Context, write func() error) error {
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if write() == nil {
			return nil
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	return errSettle
}

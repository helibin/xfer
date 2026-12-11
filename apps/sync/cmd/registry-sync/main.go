package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/httpapi"
	"registry-sync/internal/notify"
	"registry-sync/internal/service"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logCommandError(logger, err)
		os.Exit(1)
	}
}

func logCommandError(logger *slog.Logger, err error) {
	var configuration *config.Error
	if errors.As(err, &configuration) {
		attrs := []any{"reason", "invalid_configuration"}
		if configuration.Field != "" {
			attrs = append(attrs, "field", configuration.Field)
		}
		logger.Error("command_failed", append(attrs, "error", configuration.Message)...)
		return
	}
	var storage *service.StorageError
	if errors.As(err, &storage) {
		logger.Error("command_failed", "reason", storage.Error(), "field", "STORAGE.PATH", "error", storage.Message)
		return
	}
	// Other command paths return controlled codes, never raw dependency errors.
	logger.Error("command_failed", "reason", err.Error())
}

func run(logger *slog.Logger) error {
	command := "serve"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	if command == "healthcheck" {
		addr := os.Getenv("REGISTRY_SYNC_HEALTH_URL")
		if addr == "" {
			addr = "http://127.0.0.1:8080/health/ready"
		}
		c := http.Client{Timeout: 3 * time.Second}
		res, err := c.Get(addr)
		if err != nil {
			return errors.New("health_unreachable")
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return errors.New("not_ready")
		}
		return nil
	}
	path := os.Getenv("REGISTRY_SYNC_CONFIG")
	if path == "" {
		path = "config.yaml"
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch command {
	case "check":
		return nil
	case "migrate":
		if err = service.Migrate(ctx, cfg.Storage.Path); err != nil {
			var storage *service.StorageError
			if errors.As(err, &storage) {
				return storage
			}
			return errors.New("migration_failed")
		}
		return nil
	case "backup":
		if len(os.Args) != 3 {
			return errors.New("usage_backup_destination")
		}
		return backup(ctx, cfg.Storage.Path, os.Args[2])
	case "serve":
	default:
		return errors.New("unknown_command")
	}
	svc, err := service.Open(ctx, cfg, notify.New(cfg), logger)
	if err != nil {
		var storage *service.StorageError
		if errors.As(err, &storage) {
			return storage
		}
		return errors.New("service_open_failed_check_schema_and_lock")
	}
	defer svc.Close()
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); svc.Run(ctx) }()
	server := &http.Server{Addr: cfg.HTTP.Listen, Handler: httpapi.New(cfg, svc, logger), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	errCh := make(chan error, 1)
	go func() { errCh <- server.ListenAndServe() }()
	logger.Info("service_started", "address", cfg.HTTP.Listen)
	select {
	case <-ctx.Done():
	case <-workerDone:
		if ctx.Err() == nil {
			stop()
			_ = server.Close()
			return errors.New("scheduler_stopped")
		}
	case err = <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			stop()
			return errors.New("http_server_failed")
		}
	}
	stop()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
	select {
	case <-workerDone:
	case <-shutdown.Done():
		return errors.New("shutdown_timeout")
	}
	logger.Info("service_stopped")
	return nil
}

func backup(ctx context.Context, source, destination string) error {
	src, err := filepath.Abs(source)
	if err != nil {
		return errors.New("backup_invalid_path")
	}
	dst, err := filepath.Abs(destination)
	if err != nil || src == dst {
		return errors.New("backup_invalid_path")
	}
	if _, err = os.Stat(src); err != nil {
		return errors.New("backup_source_missing")
	}
	if _, err = os.Lstat(dst); !os.IsNotExist(err) {
		return errors.New("backup_destination_exists")
	}
	db, err := sql.Open("sqlite", src)
	if err != nil {
		return errors.New("backup_open_failed")
	}
	defer db.Close()
	stage, err := os.MkdirTemp(filepath.Dir(dst), ".registry-sync-backup-")
	if err != nil {
		return errors.New("backup_staging_failed")
	}
	defer os.RemoveAll(stage)
	tmp := filepath.Join(stage, "snapshot.db")
	// Stage privately: VACUUM INTO may leave partial output if interrupted.
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return errors.New("backup_failed")
	}
	if err = os.Chmod(tmp, 0600); err != nil {
		return errors.New("backup_permissions_failed")
	}
	check, err := sql.Open("sqlite", tmp)
	if err != nil {
		return errors.New("backup_verification_failed")
	}
	var integrity string
	err = check.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity)
	_ = check.Close()
	if err != nil || integrity != "ok" {
		return errors.New("backup_verification_failed")
	}
	f, err := os.OpenFile(tmp, os.O_RDWR, 0600)
	if err != nil {
		return errors.New("backup_sync_failed")
	}
	err = f.Sync()
	_ = f.Close()
	if err != nil {
		return errors.New("backup_sync_failed")
	}
	// A hard link publishes the completed file atomically without overwriting a raced destination.
	if err = os.Link(tmp, dst); err != nil {
		return errors.New("backup_publish_failed")
	}
	fmt.Println("backup_complete")
	return nil
}

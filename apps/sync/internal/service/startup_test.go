package service

import (
	"errors"
	"testing"

	"registry-sync/internal/config"
)

func TestAutomaticMigrationRejectsUnsupportedSchemaAndRollsBack(t *testing.T) {
	for _, scenario := range []string{"newer version", "wrong checksum", "failed upgrade"} {
		t.Run(scenario, func(t *testing.T) {
			cfg := testConfig(t, config.Registry{}, config.Registry{})
			db, lock, err := openDB(t.Context(), cfg.Storage.Path, true)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			defer lock.Close()
			if err := execute(t.Context(), db, initialSchema); err != nil {
				t.Fatal(err)
			}
			if err := execute(t.Context(), db, `CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,checksum TEXT NOT NULL,applied_at INTEGER NOT NULL)`); err != nil {
				t.Fatal(err)
			}
			version, sum := 1, checksum(initialSchema)
			if scenario == "newer version" {
				version = len(migrations) + 1
			}
			if scenario == "wrong checksum" {
				sum = "invalid-fixture"
			}
			if err := execute(t.Context(), db, `INSERT INTO schema_migrations VALUES(?,?,0)`, version, sum); err != nil {
				t.Fatal(err)
			}
			if scenario == "failed upgrade" {
				if err := execute(t.Context(), db, `CREATE TRIGGER fail_upgrade BEFORE INSERT ON schema_migrations WHEN NEW.version=2 BEGIN SELECT RAISE(ABORT,'private-error-fixture'); END`); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(db.Close(), lock.Close()); err != nil {
				t.Fatal(err)
			}
			_, err = Open(t.Context(), cfg, nil, nil)
			var storage *StorageError
			if !errors.As(err, &storage) || (scenario != "failed upgrade" && !errors.Is(err, errSchema)) {
				t.Fatalf("unexpected startup error: %v", err)
			}
			db, lock, err = openDB(t.Context(), cfg.Storage.Path, false)
			if err != nil {
				t.Fatalf("failed startup retained lock: %v", err)
			}
			defer db.Close()
			defer lock.Close()
			var gotVersion, tables int
			if err := db.QueryRow(`SELECT max(version) FROM schema_migrations`).Scan(&gotVersion); err != nil || gotVersion != version {
				t.Fatalf("schema changed: %d %v", gotVersion, err)
			}
			if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='channel_failures'`).Scan(&tables); err != nil || tables != 0 {
				t.Fatalf("partial migration committed: %d %v", tables, err)
			}
		})
	}
}

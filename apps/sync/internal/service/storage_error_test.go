package service

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestStorageFailureDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{&os.PathError{Op: "open", Path: "private-path-fixture", Err: os.ErrPermission}, "data directory or database is not writable by the container user"},
		{syscall.EWOULDBLOCK, "data directory is already in use by another process"},
		{errSchema, "database schema version or migration checksum is unsupported"},
		{errors.New("private-sql-fixture"), "cannot initialize database"},
	} {
		err := storageFailure(tc.cause, "cannot initialize database")
		var storage *StorageError
		if !errors.As(err, &storage) || storage.Message != tc.want || !errors.Is(err, tc.cause) || err.Error() != "storage_initialization_failed" {
			t.Fatalf("unexpected diagnostic: %#v", err)
		}
	}
}

package service

import (
	"errors"
	"os"
	"syscall"
)

// StorageError exposes controlled diagnostics without filesystem paths or SQL errors.
type StorageError struct {
	Message string
	cause   error
}

func (e *StorageError) Error() string { return "storage_initialization_failed" }
func (e *StorageError) Unwrap() error { return e.cause }

func storageFailure(err error, message string) error {
	switch {
	case errors.Is(err, os.ErrPermission):
		message = "data directory or database is not writable by the container user"
	case errors.Is(err, syscall.EWOULDBLOCK):
		message = "data directory is already in use by another process"
	case errors.Is(err, errSchema):
		message = "database schema version or migration checksum is unsupported"
	}
	return &StorageError{Message: message, cause: err}
}

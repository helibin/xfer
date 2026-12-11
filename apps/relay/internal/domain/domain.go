package domain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

const SchemaVersion = 1

const (
	AuthFailed            = "AUTH_FAILED"
	NotFound              = "NOT_FOUND"
	ChecksumMismatch      = "CHECKSUM_MISMATCH"
	DiskLimit             = "DISK_LIMIT"
	Conflict              = "CONFLICT"
	InvalidPath           = "INVALID_PATH"
	UnsupportedCapability = "UNSUPPORTED_CAPABILITY"
	InvalidConfig         = "INVALID_CONFIG"
	CorruptState          = "CORRUPT_STATE"
	Interrupted           = "INTERRUPTED"
	Internal              = "INTERNAL"
)

type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string     { return e.Code + ": " + e.Message }
func E(code, message string) error { return &Error{code, message} }

func Code(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return Interrupted
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return Internal
}

type ResourceRef struct {
	Storage string `json:"storage"`
	Key     string `json:"key"`
}

func ValidKey(key string) error {
	if key == "" || strings.ContainsAny(key, "\\\x00:?#") || strings.HasPrefix(key, "/") || path.Clean(key) != key {
		return E(InvalidPath, "invalid object key")
	}
	for _, part := range strings.Split(key, "/") {
		if part == "." || part == ".." || part == "" {
			return E(InvalidPath, "invalid object key")
		}
	}
	return nil
}

type Manifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	Size          int64  `json:"size"`
	Digest        string `json:"digest"`
	Source        string `json:"source"`
	StorageKey    string `json:"storageKey"`
}

func (m Manifest) Validate() error {
	if m.SchemaVersion != SchemaVersion || (m.Kind != "file" && m.Kind != "directory") || m.Size < 0 || len(m.Digest) != 71 || !strings.HasPrefix(m.Digest, "sha256:") {
		return E(CorruptState, "invalid artifact manifest")
	}
	for _, c := range m.Digest[7:] {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return E(CorruptState, "invalid artifact digest")
		}
	}
	if err := ValidKey(m.StorageKey); err != nil {
		return E(CorruptState, "invalid artifact key")
	}
	return nil
}

type Capabilities struct {
	ConditionalWrite bool `json:"conditionalWrite"`
	Range            bool `json:"range"`
	Multipart        bool `json:"multipart"`
	Resume           bool `json:"resume"`
	CAS              bool `json:"cas"`
}

func (c Capabilities) Require(name string) error {
	var ok bool
	switch name {
	case "conditionalWrite":
		ok = c.ConditionalWrite
	case "range":
		ok = c.Range
	case "multipart":
		ok = c.Multipart
	case "resume":
		ok = c.Resume
	case "cas":
		ok = c.CAS
	default:
		return E(UnsupportedCapability, "unknown provider capability")
	}
	if !ok {
		return E(UnsupportedCapability, fmt.Sprintf("provider does not support %s", name))
	}
	return nil
}

type ObjectInfo struct {
	Manifest Manifest `json:"manifest"`
}
type Page struct {
	Objects    []ObjectInfo `json:"objects"`
	NextCursor string       `json:"nextCursor,omitempty"`
}
type PutOptions struct{ Overwrite bool }
type DeleteOptions struct{ ExpectedDigest string }
type Store interface {
	Capabilities() Capabilities
	Stat(context.Context, string) (ObjectInfo, error)
	Get(context.Context, string) (io.ReadCloser, ObjectInfo, error)
	Put(context.Context, string, io.Reader, Manifest, PutOptions) (ObjectInfo, error)
	List(context.Context, string, string, int) (Page, error)
	Delete(context.Context, string, DeleteOptions) error
}

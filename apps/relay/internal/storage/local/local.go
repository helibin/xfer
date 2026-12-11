package local

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu-kit/xfer/apps/relay/internal/lock"
)

type Store struct{ Root string }

func (s Store) Capabilities() domain.Capabilities { return domain.Capabilities{} }
func encoded(key string) string                   { return base64.RawURLEncoding.EncodeToString([]byte(key)) }
func (s Store) ref(key string) string             { return filepath.Join(s.Root, "refs", encoded(key)+".json") }
func (s Store) blob(digest string) string {
	return filepath.Join(s.Root, "blobs", strings.TrimPrefix(digest, "sha256:"))
}

func (s Store) Stat(ctx context.Context, key string) (domain.ObjectInfo, error) {
	if err := domain.ValidKey(key); err != nil {
		return domain.ObjectInfo{}, err
	}
	if err := ctx.Err(); err != nil {
		return domain.ObjectInfo{}, err
	}
	b, err := os.ReadFile(s.ref(key))
	if errors.Is(err, os.ErrNotExist) {
		return domain.ObjectInfo{}, domain.E(domain.NotFound, "object not found")
	}
	if err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "cannot read object manifest")
	}
	var m domain.Manifest
	if json.Unmarshal(b, &m) != nil || m.Validate() != nil || m.StorageKey != key {
		return domain.ObjectInfo{}, domain.E(domain.CorruptState, "invalid object manifest")
	}
	return domain.ObjectInfo{Manifest: m}, nil
}

func (s Store) Get(ctx context.Context, key string) (io.ReadCloser, domain.ObjectInfo, error) {
	info, err := s.Stat(ctx, key)
	if err != nil {
		return nil, domain.ObjectInfo{}, err
	}
	f, err := os.Open(s.blob(info.Manifest.Digest))
	if errors.Is(err, os.ErrNotExist) {
		return nil, domain.ObjectInfo{}, domain.E(domain.ChecksumMismatch, "object payload missing")
	}
	if err != nil {
		return nil, domain.ObjectInfo{}, domain.E(domain.Internal, "cannot read object payload")
	}
	return f, info, nil
}

func (s Store) Put(ctx context.Context, key string, r io.Reader, m domain.Manifest, opts domain.PutOptions) (domain.ObjectInfo, error) {
	if err := domain.ValidKey(key); err != nil {
		return domain.ObjectInfo{}, err
	}
	if m.Validate() != nil || m.StorageKey != key {
		return domain.ObjectInfo{}, domain.E(domain.CorruptState, "invalid object manifest")
	}
	if err := os.MkdirAll(filepath.Join(s.Root, "blobs"), 0700); err != nil {
		return domain.ObjectInfo{}, domain.E(domain.DiskLimit, "cannot create object directory")
	}
	if err := os.MkdirAll(filepath.Join(s.Root, "refs"), 0700); err != nil {
		return domain.ObjectInfo{}, domain.E(domain.DiskLimit, "cannot create reference directory")
	}
	unlock, err := lockStore(filepath.Join(s.Root, "write.lock"))
	if err != nil {
		return domain.ObjectInfo{}, err
	}
	defer unlock()
	old, err := s.Stat(ctx, key)
	if err == nil {
		if old.Manifest.Digest == m.Digest && old.Manifest.Kind == m.Kind {
			return old, nil
		}
		if !opts.Overwrite {
			return domain.ObjectInfo{}, domain.E(domain.Conflict, "object exists with different content")
		}
	} else if domain.Code(err) != domain.NotFound {
		return domain.ObjectInfo{}, err
	}
	f, err := os.CreateTemp(filepath.Join(s.Root, "blobs"), ".part-*")
	if err != nil {
		return domain.ObjectInfo{}, domain.E(domain.DiskLimit, "cannot create object temp file")
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), &contextReader{ctx, r})
	if err != nil {
		f.Close()
		if ctx.Err() != nil {
			return domain.ObjectInfo{}, ctx.Err()
		}
		return domain.ObjectInfo{}, domain.E(domain.DiskLimit, "cannot write object")
	}
	if n != m.Size || "sha256:"+hex.EncodeToString(h.Sum(nil)) != m.Digest {
		f.Close()
		return domain.ObjectInfo{}, domain.E(domain.ChecksumMismatch, "object digest mismatch")
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return domain.ObjectInfo{}, domain.E(domain.DiskLimit, "cannot sync object")
	}
	if err := f.Close(); err != nil {
		return domain.ObjectInfo{}, domain.E(domain.DiskLimit, "cannot close object")
	}
	if _, err := os.Stat(s.blob(m.Digest)); errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(f.Name(), s.blob(m.Digest)); err != nil {
			return domain.ObjectInfo{}, domain.E(domain.DiskLimit, "cannot commit object")
		}
	} else if err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "cannot inspect object")
	}
	b, _ := json.Marshal(m)
	if err := atomicWrite(s.ref(key), b); err != nil {
		return domain.ObjectInfo{}, err
	}
	return domain.ObjectInfo{Manifest: m}, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func atomicWrite(name string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".ref-*")
	if err != nil {
		return domain.E(domain.DiskLimit, "cannot create manifest temp file")
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return domain.E(domain.DiskLimit, "cannot write manifest")
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return domain.E(domain.DiskLimit, "cannot sync manifest")
	}
	if err = f.Close(); err != nil {
		return domain.E(domain.DiskLimit, "cannot close manifest")
	}
	if err = os.Rename(f.Name(), name); err != nil {
		return domain.E(domain.DiskLimit, "cannot commit manifest")
	}
	return nil
}

func lockStore(name string) (func(), error) {
	h, err := lock.Acquire(name)
	if errors.Is(err, lock.ErrBusy) {
		return nil, domain.E(domain.Conflict, "object store is locked")
	}
	if err != nil {
		return nil, domain.E(domain.DiskLimit, "cannot lock object store")
	}
	return func() { _ = h.Release() }, nil
}

func (s Store) List(ctx context.Context, prefix, cursor string, limit int) (domain.Page, error) {
	if limit < 1 || limit > 1000 {
		return domain.Page{}, domain.E(domain.InvalidConfig, "invalid list limit")
	}
	entries, err := os.ReadDir(filepath.Join(s.Root, "refs"))
	if errors.Is(err, os.ErrNotExist) {
		return domain.Page{}, nil
	}
	if err != nil {
		return domain.Page{}, domain.E(domain.Internal, "cannot list objects")
	}
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := base64.RawURLEncoding.DecodeString(strings.TrimSuffix(e.Name(), ".json"))
		if err == nil && strings.HasPrefix(string(b), prefix) && string(b) > cursor {
			keys = append(keys, string(b))
		}
	}
	sort.Strings(keys)
	page := domain.Page{Objects: make([]domain.ObjectInfo, 0, limit)}
	for i, key := range keys {
		if i == limit {
			page.NextCursor = keys[i-1]
			break
		}
		if err := ctx.Err(); err != nil {
			return domain.Page{}, err
		}
		info, err := s.Stat(ctx, key)
		if err != nil {
			return domain.Page{}, err
		}
		page.Objects = append(page.Objects, info)
	}
	return page, nil
}

func (s Store) Delete(ctx context.Context, key string, opts domain.DeleteOptions) error {
	if err := domain.ValidKey(key); err != nil {
		return err
	}
	unlock, err := lockStore(filepath.Join(s.Root, "write.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	info, err := s.Stat(ctx, key)
	if err != nil {
		return err
	}
	if opts.ExpectedDigest == "" || opts.ExpectedDigest != info.Manifest.Digest {
		return domain.E(domain.UnsupportedCapability, "delete requires expected digest")
	}
	if err := os.Remove(s.ref(key)); err != nil {
		return domain.E(domain.Internal, "cannot delete object reference")
	}
	return nil
}

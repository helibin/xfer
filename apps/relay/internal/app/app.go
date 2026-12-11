package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/qiniu-kit/xfer/apps/relay/internal/artifact"
	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu-kit/xfer/apps/relay/internal/state"
)

type App struct {
	Provider        domain.Store
	Tasks           state.Store
	Tmp             string
	MaxWorkingBytes int64
}

func (a App) Put(ctx context.Context, source, key string, overwrite bool) (state.Task, error) {
	if err := domain.ValidKey(key); err != nil {
		return state.Task{}, err
	}
	t, err := state.New("put", source, key)
	if err != nil {
		return t, err
	}
	return a.put(ctx, t, source, key, overwrite)
}

func (a App) ResumePut(ctx context.Context, id, source, key string, overwrite bool) (state.Task, error) {
	h, err := a.Tasks.Acquire(id)
	if err != nil {
		return state.Task{}, err
	}
	defer h.Release()
	t, err := a.Tasks.Load(id)
	if err != nil {
		return t, err
	}
	if err = domain.ValidKey(key); err != nil {
		return t, err
	}
	if !t.Matches("put", source, key) {
		return t, domain.E(domain.Conflict, "task inputs or status do not match")
	}
	return a.putLocked(ctx, t, source, key, overwrite)
}

func (a App) put(ctx context.Context, t state.Task, source, key string, overwrite bool) (state.Task, error) {
	h, err := a.Tasks.Acquire(t.ID)
	if err != nil {
		return t, err
	}
	defer h.Release()
	return a.putLocked(ctx, t, source, key, overwrite)
}

func (a App) putLocked(ctx context.Context, t state.Task, source, key string, overwrite bool) (state.Task, error) {
	var err error
	t.ErrorCode = ""
	t.Bytes = 0
	t.Digest = ""
	t.Status = "pending"
	if err = a.Tasks.SaveLocked(t); err != nil {
		return t, err
	}
	finish := func(err error) (state.Task, error) {
		if err != nil {
			t.Status = "failed"
			if errors.Is(err, context.Canceled) {
				t.Status = "interrupted"
			}
			t.ErrorCode = domain.Code(err)
		} else {
			t.Status = "succeeded"
		}
		if saveErr := a.Tasks.SaveLocked(t); saveErr != nil {
			return t, saveErr
		}
		return t, err
	}
	t.Status = "running"
	if err = a.Tasks.SaveLocked(t); err != nil {
		return t, err
	}
	staged, m, err := artifact.Prepare(ctx, source, a.Tmp, key, a.MaxWorkingBytes)
	if err != nil {
		return finish(err)
	}
	defer os.Remove(staged)
	t.Status = "verifying"
	t.Bytes = m.Size
	t.Digest = m.Digest
	if err = a.Tasks.SaveLocked(t); err != nil {
		return t, err
	}
	f, err := os.Open(staged)
	if err != nil {
		return finish(domain.E(domain.Internal, "cannot read staged artifact"))
	}
	defer f.Close()
	t.Status = "committing"
	if err = a.Tasks.SaveLocked(t); err != nil {
		return t, err
	}
	_, err = a.Provider.Put(ctx, key, f, m, domain.PutOptions{Overwrite: overwrite})
	return finish(err)
}

func (a App) Get(ctx context.Context, key, target string, overwrite bool) (state.Task, error) {
	if err := domain.ValidKey(key); err != nil {
		return state.Task{}, err
	}
	if target == "" {
		return state.Task{}, domain.E(domain.InvalidPath, "output path required")
	}
	t, err := state.New("get", key, target)
	if err != nil {
		return t, err
	}
	return a.get(ctx, t, key, target, overwrite)
}

func (a App) ResumeGet(ctx context.Context, id, key, target string, overwrite bool) (state.Task, error) {
	h, err := a.Tasks.Acquire(id)
	if err != nil {
		return state.Task{}, err
	}
	defer h.Release()
	t, err := a.Tasks.Load(id)
	if err != nil {
		return t, err
	}
	if err = domain.ValidKey(key); err != nil {
		return t, err
	}
	if !t.Matches("get", key, target) {
		return t, domain.E(domain.Conflict, "task inputs or status do not match")
	}
	return a.getLocked(ctx, t, key, target, overwrite)
}

func (a App) get(ctx context.Context, t state.Task, key, target string, overwrite bool) (state.Task, error) {
	h, err := a.Tasks.Acquire(t.ID)
	if err != nil {
		return t, err
	}
	defer h.Release()
	return a.getLocked(ctx, t, key, target, overwrite)
}

func (a App) getLocked(ctx context.Context, t state.Task, key, target string, overwrite bool) (state.Task, error) {
	var err error
	t.ErrorCode = ""
	t.Bytes = 0
	t.Digest = ""
	t.Status = "pending"
	if err = a.Tasks.SaveLocked(t); err != nil {
		return t, err
	}
	finish := func(err error) (state.Task, error) {
		if err != nil {
			t.Status = "failed"
			if errors.Is(err, context.Canceled) {
				t.Status = "interrupted"
			}
			t.ErrorCode = domain.Code(err)
		} else {
			t.Status = "succeeded"
		}
		if saveErr := a.Tasks.SaveLocked(t); saveErr != nil {
			return t, saveErr
		}
		return t, err
	}
	t.Status = "running"
	if err = a.Tasks.SaveLocked(t); err != nil {
		return t, err
	}
	r, info, err := a.Provider.Get(ctx, key)
	if err != nil {
		return finish(err)
	}
	defer r.Close()
	m := info.Manifest
	t.Bytes = m.Size
	t.Digest = m.Digest
	if m.Size > a.MaxWorkingBytes {
		return finish(domain.E(domain.DiskLimit, "working byte limit exceeded"))
	}
	parent := filepath.Dir(target)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return finish(domain.E(domain.DiskLimit, "cannot create output parent"))
	}
	f, err := os.CreateTemp(parent, ".xfer-*")
	if err != nil {
		return finish(domain.E(domain.DiskLimit, "cannot create output temp file"))
	}
	staged := f.Name()
	defer os.Remove(staged)
	if _, err = io.CopyN(f, &cancelReader{ctx, r}, m.Size); err != nil {
		f.Close()
		if ctx.Err() != nil {
			return finish(ctx.Err())
		}
		var pathErr *os.PathError
		if errors.As(err, &pathErr) && pathErr.Op == "write" {
			return finish(domain.E(domain.DiskLimit, "cannot write output"))
		}
		return finish(domain.E(domain.ChecksumMismatch, "incomplete object"))
	}
	var extra [1]byte
	n, readErr := r.Read(extra[:])
	if n != 0 || readErr != io.EOF {
		f.Close()
		return finish(domain.E(domain.ChecksumMismatch, "object size mismatch"))
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return finish(domain.E(domain.DiskLimit, "cannot sync output"))
	}
	if err = f.Close(); err != nil {
		return finish(domain.E(domain.DiskLimit, "cannot close output"))
	}
	t.Status = "verifying"
	if err = a.Tasks.SaveLocked(t); err != nil {
		return t, err
	}
	digest, size, err := artifact.FileDigest(staged)
	if err != nil {
		return finish(domain.E(domain.Internal, "cannot verify output"))
	}
	if digest != m.Digest || size != m.Size {
		return finish(domain.E(domain.ChecksumMismatch, "object digest mismatch"))
	}
	if err = ctx.Err(); err != nil {
		return finish(err)
	}
	ready := staged
	if m.Kind == "directory" {
		ready, err = os.MkdirTemp(parent, ".xfer-dir-*")
		if err != nil {
			return finish(domain.E(domain.DiskLimit, "cannot create output temp directory"))
		}
		defer os.RemoveAll(ready)
		if err = artifact.Extract(ctx, staged, ready, a.MaxWorkingBytes); err != nil {
			return finish(err)
		}
	}
	if existing, statErr := os.Lstat(target); statErr == nil {
		if existing.IsDir() != (m.Kind == "directory") && !overwrite {
			return finish(domain.E(domain.Conflict, "output exists with different type"))
		}
		if !overwrite {
			if existing.Mode().IsRegular() && m.Kind == "file" {
				oldDigest, _, e := artifact.FileDigest(target)
				if e == nil && oldDigest == m.Digest {
					return finish(nil)
				}
			}
			if existing.IsDir() && m.Kind == "directory" {
				oldPath, old, e := artifact.Prepare(ctx, target, a.Tmp, key, a.MaxWorkingBytes)
				if e == nil {
					os.Remove(oldPath)
					if old.Digest == m.Digest {
						return finish(nil)
					}
				}
			}
			return finish(domain.E(domain.Conflict, "output exists with different content"))
		}
		if !existing.Mode().IsRegular() && !existing.IsDir() {
			return finish(domain.E(domain.InvalidPath, "output is not a regular file or directory"))
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return finish(domain.E(domain.Internal, "cannot inspect output"))
	}
	t.Status = "committing"
	if err = a.Tasks.SaveLocked(t); err != nil {
		return t, err
	}
	if err = commit(ready, target, overwrite); err != nil {
		return finish(err)
	}
	return finish(nil)
}

type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func commit(staged, target string, overwrite bool) error {
	if !overwrite {
		return publish(staged, target)
	}
	_, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return publish(staged, target)
	}
	if err != nil {
		return domain.E(domain.Internal, "cannot inspect output")
	}
	backup, err := os.MkdirTemp(filepath.Dir(target), ".xfer-backup-*")
	if err != nil {
		return domain.E(domain.DiskLimit, "cannot create backup")
	}
	previous := filepath.Join(backup, "previous")
	if err = os.Rename(target, previous); err != nil {
		os.Remove(backup)
		return domain.E(domain.DiskLimit, "cannot move existing output")
	}
	if err = publish(staged, target); err != nil {
		if restoreErr := renameNoReplace(previous, target); restoreErr != nil {
			return domain.E(domain.Code(err), "cannot restore output; original retained in "+filepath.Base(backup))
		}
		os.Remove(backup)
		return err
	}
	if err = os.RemoveAll(backup); err != nil {
		return domain.E(domain.Internal, "cannot remove output backup")
	}
	return nil
}

func publish(staged, target string) error {
	err := renameNoReplace(staged, target)
	if errors.Is(err, os.ErrExist) {
		return domain.E(domain.Conflict, "output already exists")
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return domain.E(domain.UnsupportedCapability, "safe output publication unavailable")
	}
	if err != nil {
		return domain.E(domain.DiskLimit, "cannot commit output without replacing it")
	}
	return nil
}

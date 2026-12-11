package artifact

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

const MaxEntries = 100000

func Digest(r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), n, err
}

func FileDigest(name string) (string, int64, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	return Digest(f)
}

func Prepare(ctx context.Context, source, tmpDir, key string, maxBytes int64) (string, domain.Manifest, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return "", domain.Manifest{}, domain.E(domain.NotFound, "source not found")
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return "", domain.Manifest{}, domain.E(domain.InvalidPath, "source must be a regular file or directory")
	}
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return "", domain.Manifest{}, domain.E(domain.DiskLimit, "cannot create working directory")
	}
	f, err := os.CreateTemp(tmpDir, "artifact-*")
	if err != nil {
		return "", domain.Manifest{}, domain.E(domain.DiskLimit, "cannot create working file")
	}
	name := f.Name()
	defer func() {
		f.Close()
		if err != nil {
			os.Remove(name)
		}
	}()
	kind := "file"
	if info.IsDir() {
		kind = "directory"
		err = archiveDir(ctx, f, source, maxBytes)
	} else {
		var src *os.File
		src, err = os.Open(source)
		if err == nil {
			err = copyBounded(ctx, f, src, maxBytes)
		}
	}
	if err != nil {
		os.Remove(name)
		return "", domain.Manifest{}, err
	}
	if err = f.Sync(); err != nil {
		os.Remove(name)
		return "", domain.Manifest{}, domain.E(domain.DiskLimit, "cannot sync working file")
	}
	if err = f.Close(); err != nil {
		os.Remove(name)
		return "", domain.Manifest{}, domain.E(domain.DiskLimit, "cannot close working file")
	}
	digest, size, err := FileDigest(name)
	if err != nil {
		os.Remove(name)
		return "", domain.Manifest{}, domain.E(domain.Internal, "cannot hash working file")
	}
	return name, domain.Manifest{SchemaVersion: 1, Kind: kind, Size: size, Digest: digest, Source: "local", StorageKey: key}, nil
}

func copyBounded(ctx context.Context, dst io.Writer, src io.ReadCloser, limit int64) error {
	if src == nil {
		return domain.E(domain.NotFound, "source unavailable")
	}
	defer src.Close()
	buf := make([]byte, 32*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := src.Read(buf)
		if n > 0 {
			total += int64(n)
			if total > limit {
				return domain.E(domain.DiskLimit, "working byte limit exceeded")
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return domain.E(domain.DiskLimit, "cannot write working file")
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return domain.E(domain.Internal, "cannot read source")
		}
	}
}

func archiveDir(ctx context.Context, out io.Writer, root string, limit int64) error {
	w := tar.NewWriter(&boundedWriter{w: out, remaining: limit})
	count := 0
	var total int64
	err := filepath.WalkDir(root, func(name string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return domain.E(domain.InvalidPath, "cannot read source directory")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == root {
			return nil
		}
		count++
		if count > MaxEntries {
			return domain.E(domain.DiskLimit, "too many directory entries")
		}
		info, err := entry.Info()
		if err != nil {
			return domain.E(domain.InvalidPath, "cannot stat source entry")
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return domain.E(domain.InvalidPath, "links and special files are not supported")
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return domain.E(domain.InvalidPath, "invalid source entry")
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return domain.E(domain.InvalidPath, "invalid source entry")
		}
		header.Name = filepath.ToSlash(rel)
		if info.IsDir() {
			header.Name += "/"
		} else {
			total += info.Size()
			if total > limit {
				return domain.E(domain.DiskLimit, "working byte limit exceeded")
			}
		}
		header.Mode = 0600
		if info.IsDir() {
			header.Mode = 0700
		}
		header.ModTime = time.Time{}
		if err := w.WriteHeader(header); err != nil {
			return domain.E(domain.DiskLimit, "cannot write archive")
		}
		if info.IsDir() {
			return nil
		}
		f, err := os.Open(name)
		if err != nil {
			return domain.E(domain.InvalidPath, "cannot open source entry")
		}
		defer f.Close()
		if _, err := io.CopyN(w, f, info.Size()); err != nil {
			return domain.E(domain.Internal, "source changed during archive")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return domain.E(domain.DiskLimit, "cannot finish archive")
	}
	return nil
}

type boundedWriter struct {
	w         io.Writer
	remaining int64
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > b.remaining {
		return 0, domain.E(domain.DiskLimit, "archive byte limit exceeded")
	}
	n, err := b.w.Write(p)
	b.remaining -= int64(n)
	return n, err
}

func Extract(ctx context.Context, archive, target string, maxBytes int64) error {
	f, err := os.Open(archive)
	if err != nil {
		return domain.E(domain.NotFound, "artifact unavailable")
	}
	defer f.Close()
	r := tar.NewReader(f)
	count := 0
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return domain.E(domain.ChecksumMismatch, "invalid directory archive")
		}
		count++
		if count > MaxEntries {
			return domain.E(domain.DiskLimit, "too many archive entries")
		}
		name := strings.TrimSuffix(h.Name, "/")
		localName := filepath.FromSlash(name)
		if !filepath.IsLocal(localName) || strings.ContainsAny(name, "\\\x00:") || path.Clean(name) != name {
			return domain.E(domain.InvalidPath, "unsafe archive path")
		}
		for _, p := range strings.Split(name, "/") {
			if p == ".." || p == "" || p == "." {
				return domain.E(domain.InvalidPath, "unsafe archive path")
			}
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA && h.Typeflag != tar.TypeDir {
			return domain.E(domain.InvalidPath, "unsupported archive entry")
		}
		if h.Size < 0 || h.Size > maxBytes-total {
			return domain.E(domain.DiskLimit, "archive size limit exceeded")
		}
		if h.Typeflag == tar.TypeDir && h.Size != 0 {
			return domain.E(domain.InvalidPath, "invalid directory entry")
		}
		full := filepath.Join(target, localName)
		if h.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(full, 0700); err != nil {
				return domain.E(domain.DiskLimit, "cannot create directory")
			}
			continue
		}
		total += h.Size
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			return domain.E(domain.DiskLimit, "cannot create directory")
		}
		if _, err := os.Lstat(full); err == nil {
			return domain.E(domain.InvalidPath, "duplicate archive path")
		}
		out, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return domain.E(domain.DiskLimit, "cannot create extracted file")
		}
		_, err = io.CopyN(out, r, h.Size)
		closeErr := out.Close()
		if err != nil || closeErr != nil {
			return domain.E(domain.ChecksumMismatch, fmt.Sprintf("cannot extract archive entry %d", count))
		}
	}
}

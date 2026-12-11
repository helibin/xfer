package kodo

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"

	"github.com/qiniu-kit/xfer/apps/relay/internal/artifact"
	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

const MaxSize = 64 << 20
const maxManifest = 64 << 10

type objects interface {
	read(context.Context, string) (io.ReadCloser, error)
	insert(context.Context, string, io.Reader, int64) error
	list(context.Context, string, string, int) ([]string, string, error)
}

type Store struct {
	root string
	objects
}

type reference struct {
	domain.Manifest
	Payload string `json:"payload"`
}

func (s Store) Capabilities() domain.Capabilities {
	return domain.Capabilities{ConditionalWrite: true}
}

// Check authenticates a bounded read-only list without fetching object contents.
func (s Store) Check(ctx context.Context) error {
	_, _, err := s.list(ctx, s.root, "", 1)
	return err
}

func (s Store) ref(key string) string { return s.root + "refs/" + key }

func (s Store) load(ctx context.Context, key string) (reference, error) {
	if err := domain.ValidKey(key); err != nil {
		return reference{}, err
	}
	r, err := s.read(ctx, s.ref(key))
	if err != nil {
		return reference{}, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxManifest+1))
	if err != nil {
		if ctx.Err() != nil {
			return reference{}, ctx.Err()
		}
		return reference{}, domain.E(domain.Internal, "cannot read Kodo reference")
	}
	var ref reference
	if len(b) > maxManifest || json.Unmarshal(b, &ref) != nil || ref.Validate() != nil || ref.StorageKey != key || ref.Size > MaxSize || len(ref.Payload) != 32 || strings.ToLower(ref.Payload) != ref.Payload {
		return reference{}, domain.E(domain.CorruptState, "invalid Kodo reference")
	}
	if _, err := hex.DecodeString(ref.Payload); err != nil {
		return reference{}, domain.E(domain.CorruptState, "invalid Kodo payload ID")
	}
	return ref, nil
}

func (s Store) Stat(ctx context.Context, key string) (domain.ObjectInfo, error) {
	ref, err := s.load(ctx, key)
	return domain.ObjectInfo{Manifest: ref.Manifest}, err
}

func (s Store) Get(ctx context.Context, key string) (io.ReadCloser, domain.ObjectInfo, error) {
	ref, err := s.load(ctx, key)
	if err != nil {
		return nil, domain.ObjectInfo{}, err
	}
	r, err := s.read(ctx, s.root+"payloads/"+ref.Payload)
	if domain.Code(err) == domain.NotFound {
		err = domain.E(domain.ChecksumMismatch, "Kodo payload missing")
	}
	return r, domain.ObjectInfo{Manifest: ref.Manifest}, err
}

func (s Store) Put(ctx context.Context, key string, r io.Reader, m domain.Manifest, opts domain.PutOptions) (domain.ObjectInfo, error) {
	if err := domain.ValidKey(key); err != nil {
		return domain.ObjectInfo{}, err
	}
	if opts.Overwrite {
		return domain.ObjectInfo{}, domain.E(domain.UnsupportedCapability, "Kodo does not support overwriting remote references")
	}
	if m.Validate() != nil || m.StorageKey != key {
		return domain.ObjectInfo{}, domain.E(domain.CorruptState, "invalid artifact manifest")
	}
	if m.Size > MaxSize {
		return domain.ObjectInfo{}, domain.E(domain.DiskLimit, "Kodo form upload limit exceeded")
	}
	old, err := s.Stat(ctx, key)
	if err == nil {
		return sameArtifact(old, m)
	}
	if domain.Code(err) != domain.NotFound {
		return domain.ObjectInfo{}, err
	}
	// The form upload is bounded; verify the exact bytes before sending them.
	payload, err := io.ReadAll(io.LimitReader(r, m.Size+1))
	if err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "cannot read staged payload")
	}
	digest, size, _ := artifact.Digest(bytes.NewReader(payload))
	if digest != m.Digest || size != m.Size {
		return domain.ObjectInfo{}, domain.E(domain.ChecksumMismatch, "payload does not match manifest")
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return domain.ObjectInfo{}, domain.E(domain.Internal, "cannot create Kodo payload ID")
	}
	ref := reference{m, hex.EncodeToString(id[:])}
	ref.Source = "kodo"
	b, _ := json.Marshal(ref)
	if len(b) > maxManifest {
		return domain.ObjectInfo{}, domain.E(domain.InvalidPath, "Kodo reference too large")
	}
	if err := s.insert(ctx, s.root+"payloads/"+ref.Payload, bytes.NewReader(payload), size); err != nil {
		return domain.ObjectInfo{}, err
	}
	err = s.insert(ctx, s.ref(key), bytes.NewReader(b), int64(len(b)))
	if domain.Code(err) == domain.Conflict {
		old, readErr := s.Stat(ctx, key)
		if readErr != nil {
			return domain.ObjectInfo{}, err
		}
		return sameArtifact(old, m)
	}
	return domain.ObjectInfo{Manifest: ref.Manifest}, err
}

func sameArtifact(old domain.ObjectInfo, m domain.Manifest) (domain.ObjectInfo, error) {
	if old.Manifest.Digest != m.Digest || old.Manifest.Kind != m.Kind || old.Manifest.Size != m.Size {
		return domain.ObjectInfo{}, domain.E(domain.Conflict, "object exists with different content")
	}
	return old, nil
}

func (s Store) List(ctx context.Context, prefix, cursor string, limit int) (domain.Page, error) {
	if limit < 1 || limit > 1000 {
		return domain.Page{}, domain.E(domain.InvalidConfig, "invalid list limit")
	}
	if prefix != "" && domain.ValidKey(strings.TrimSuffix(prefix, "/")) != nil {
		return domain.Page{}, domain.E(domain.InvalidPath, "invalid list prefix")
	}
	keys, next, err := s.list(ctx, s.ref(prefix), cursor, limit)
	if err != nil {
		return domain.Page{}, err
	}
	page := domain.Page{NextCursor: next}
	for _, object := range keys {
		if !strings.HasPrefix(object, s.ref(prefix)) {
			return domain.Page{}, domain.E(domain.CorruptState, "Kodo list returned an out-of-prefix object")
		}
		info, err := s.Stat(ctx, strings.TrimPrefix(object, s.ref("")))
		if err != nil {
			return domain.Page{}, err
		}
		page.Objects = append(page.Objects, info)
	}
	return page, nil
}

func (s Store) Delete(context.Context, string, domain.DeleteOptions) error {
	return domain.E(domain.UnsupportedCapability, "Kodo deletion is not supported")
}

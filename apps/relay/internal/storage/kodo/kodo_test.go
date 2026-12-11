package kodo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/qiniu-kit/xfer/apps/relay/internal/artifact"
	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu/go-sdk/v7/auth"
	"github.com/qiniu/go-sdk/v7/client"
	"github.com/qiniu/go-sdk/v7/storage"
)

type fakeObjects struct {
	data map[string][]byte
	keys []string
	race []byte
}

func TestSDKInsertUsesObjectScopedInsertOnlyPolicy(t *testing.T) {
	const key = "xfer/test/refs/demo"
	var reject atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Reqid", "test-request")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fields := strings.Split(r.FormValue("token"), ":")
		if len(fields) != 3 || fields[0] != "test-ak" {
			t.Error("invalid upload token structure")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		b, err := base64.URLEncoding.DecodeString(fields[2])
		var p storage.PutPolicy
		if err != nil || json.Unmarshal(b, &p) != nil || p.Scope != "bucket:"+key || p.InsertOnly != 1 || p.FsizeLimit != 5 || r.FormValue("key") != key {
			t.Errorf("incorrect upload policy or key: %+v", p)
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil || string(data) != "hello" {
			t.Errorf("incorrect upload payload: %q, %v", data, err)
		}
		w.Header().Set("Content-Type", "application/json")
		if reject.Load() {
			w.WriteHeader(614)
			_, _ = io.WriteString(w, `{"error":"secret detail"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(storage.PutRet{Key: key})
	}))
	defer server.Close()
	cfg := &storage.Config{UseHTTPS: true, Region: &storage.Region{SrcUpHosts: []string{server.URL}}}
	s := sdk{bucket: "bucket", cred: auth.New("test-ak", "test-sk"), upload: storage.NewFormUploaderEx(cfg, &client.Client{Client: server.Client()})}
	if err := s.insert(context.Background(), key, strings.NewReader("hello"), 5); err != nil {
		t.Fatal(err)
	}
	reject.Store(true)
	if err := s.insert(context.Background(), key, strings.NewReader("hello"), 5); domain.Code(err) != domain.Conflict || strings.Contains(err.Error(), "secret detail") {
		t.Fatalf("unexpected conflict error: %v", err)
	}
}

func (f *fakeObjects) read(_ context.Context, key string) (io.ReadCloser, error) {
	b, ok := f.data[key]
	if !ok {
		return nil, statusError(404)
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (f *fakeObjects) insert(_ context.Context, key string, r io.Reader, size int64) error {
	if strings.Contains(key, "/refs/") && f.race != nil {
		f.data[key] = f.race
	}
	if _, ok := f.data[key]; ok {
		return statusError(614)
	}
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return domain.E(domain.Internal, "invalid test upload")
	}
	f.data[key] = b
	return nil
}

func (f *fakeObjects) list(_ context.Context, prefix, cursor string, limit int) ([]string, string, error) {
	if prefix != "test/refs/files/" || cursor != "cursor" || limit != 1 {
		return nil, "", domain.E(domain.Internal, "invalid test list")
	}
	return f.keys, "next", nil
}

func manifest(key, body string) domain.Manifest {
	digest, size, _ := artifact.Digest(strings.NewReader(body))
	return domain.Manifest{SchemaVersion: 1, Kind: "file", Size: size, Digest: digest, Source: "local", StorageKey: key}
}

func TestStorePublishesOnlyVerifiedPayload(t *testing.T) {
	ctx := context.Background()
	f := &fakeObjects{data: map[string][]byte{}}
	s := Store{"test/", f}
	key := "files/one"
	m := manifest(key, "hello")
	put := func(body string, m domain.Manifest, overwrite bool) error {
		_, err := s.Put(ctx, key, strings.NewReader(body), m, domain.PutOptions{Overwrite: overwrite})
		return err
	}
	if err := put("wrong", m, false); domain.Code(err) != domain.ChecksumMismatch || len(f.data) != 0 {
		t.Fatalf("invalid payload was accepted: %v", err)
	}
	if err := put("hello", m, false); err != nil {
		t.Fatal(err)
	}
	if err := put("hello", m, false); err != nil || len(f.data) != 2 {
		t.Fatalf("repeat was not idempotent: %v", err)
	}
	if err := put("other", manifest(key, "other"), false); domain.Code(err) != domain.Conflict {
		t.Fatalf("expected conflict: %v", err)
	}
	if err := put("hello", m, true); domain.Code(err) != domain.UnsupportedCapability {
		t.Fatalf("expected unsupported overwrite: %v", err)
	}
	r, info, err := s.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	r.Close()
	if err != nil || string(b) != "hello" || info.Manifest.Digest != m.Digest {
		t.Fatalf("unexpected artifact: %q, %v", b, err)
	}
	f.keys = []string{s.ref(key)}
	page, err := s.List(ctx, "files/", "cursor", 1)
	if err != nil || page.NextCursor != "next" || len(page.Objects) != 1 || page.Objects[0].Manifest.StorageKey != key {
		t.Fatalf("unexpected page: %+v, %v", page, err)
	}
	f.keys = []string{"outside/refs/files/one"}
	if _, err := s.List(ctx, "files/", "cursor", 1); domain.Code(err) != domain.CorruptState {
		t.Fatalf("out-of-prefix list: %v", err)
	}
}

func TestConcurrentReferenceWinnerIsPreserved(t *testing.T) {
	ctx := context.Background()
	key := "object"
	winner := &fakeObjects{data: map[string][]byte{}}
	s := Store{"test/", winner}
	if _, err := s.Put(ctx, key, strings.NewReader("winner"), manifest(key, "winner"), domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	ref := winner.data[s.ref(key)]
	for _, body := range []string{"winner", "loser"} {
		remote := &fakeObjects{data: map[string][]byte{}, race: ref}
		candidate := Store{s.root, remote}
		_, err := candidate.Put(ctx, key, strings.NewReader(body), manifest(key, body), domain.PutOptions{})
		if body == "winner" && err != nil || body == "loser" && domain.Code(err) != domain.Conflict {
			t.Fatalf("%s: %v", body, err)
		}
		if !bytes.Equal(remote.data[s.ref(key)], ref) {
			t.Fatal("winning reference was changed")
		}
	}
}

func TestSignedDownloadRejectsRedirect(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("e") == "" || !strings.HasPrefix(r.URL.Query().Get("token"), "test-ak:") {
			t.Error("download did not carry a signed token")
		}
		if r.URL.Path == "/test/refs/redirect" {
			http.Redirect(w, r, "/unexpected", http.StatusFound)
			return
		}
		if r.URL.Path == "/unexpected" {
			t.Error("redirect was followed")
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	s := New("test-bucket", "test", server.URL, "test-ak", "test-sk")
	backend := s.objects.(*sdk)
	backend.http.Transport = server.Client().Transport
	for key, code := range map[string]string{"redirect": domain.Internal, "denied": domain.AuthFailed} {
		_, err := s.Stat(context.Background(), key)
		if domain.Code(err) != code || strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "test-ak") {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}

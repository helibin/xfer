package local

import (
	"context"
	"strings"
	"testing"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

func TestProviderContract(t *testing.T) {
	s := Store{Root: t.TempDir()}
	ctx := context.Background()
	if err := s.Capabilities().Require("cas"); domain.Code(err) != domain.UnsupportedCapability {
		t.Fatalf("CAS capability: %v", err)
	}
	if _, err := s.Stat(ctx, "../escape"); domain.Code(err) != domain.InvalidPath {
		t.Fatalf("unsafe key: %v", err)
	}
	m := domain.Manifest{SchemaVersion: 1, Kind: "file", Size: 3, Digest: "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", Source: "local", StorageKey: "a/b"}
	if _, err := s.Put(ctx, "a/b", strings.NewReader("abc"), m, domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	page, err := s.List(ctx, "a/", "", 10)
	if err != nil || len(page.Objects) != 1 || page.Objects[0].Manifest.StorageKey != "a/b" {
		t.Fatalf("list: %+v %v", page, err)
	}
	if err := s.Delete(ctx, "a/b", domain.DeleteOptions{}); domain.Code(err) != domain.UnsupportedCapability {
		t.Fatalf("unconditional delete: %v", err)
	}
	if err := s.Delete(ctx, "a/b", domain.DeleteOptions{ExpectedDigest: m.Digest}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "a/b"); domain.Code(err) != domain.NotFound {
		t.Fatalf("deleted object: %v", err)
	}
}

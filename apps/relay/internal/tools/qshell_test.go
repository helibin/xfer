package tools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

func TestEnsureQshellVerifiesAndInstallsAtomically(t *testing.T) {
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tarw := tar.NewWriter(gz)
	binary := []byte("fake qshell")
	if err := tarw.WriteHeader(&tar.Header{Name: "qshell", Mode: 0700, Size: int64(len(binary))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarw.Write(binary); err != nil {
		t.Fatal(err)
	}
	if err := tarw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive.Bytes()) }))
	defer server.Close()
	hash := fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))
	root := t.TempDir()
	path, err := ensureQshell(context.Background(), root, "darwin-amd64", server.URL, hash, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(binary) {
		t.Fatalf("installed qshell: %q %v", got, err)
	}
	if info, err := os.Stat(filepath.Join(root, "tools", "qshell-2.22.1-darwin-amd64", "qshell")); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("permissions: %v", err)
	}
}

func TestEnsureQshellCanceledBodyKeepsOldBinaryAndRetries(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	root := t.TempDir()
	dir := filepath.Join(root, "tools", "qshell-2.22.1-darwin-amd64")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "qshell")
	if err := os.WriteFile(old, []byte("old binary"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	_, err := ensureQshell(ctx, root, "darwin-amd64", server.URL, "expected", server.Client())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled download returned %v", err)
	}
	if got, _ := os.ReadFile(old); string(got) != "old binary" {
		t.Fatalf("old binary changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "qshell.tar.gz")); !os.IsNotExist(err) {
		t.Fatal("partial archive cached")
	}
	// A retry reaches the server again rather than trusting an incomplete download.
	retry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("different")) }))
	defer retry.Close()
	if _, err := ensureQshell(context.Background(), root, "darwin-amd64", retry.URL, "expected", retry.Client()); domain.Code(err) != domain.ChecksumMismatch {
		t.Fatalf("retry error: %v", err)
	}
}

func TestEnsureQshellRejectsChecksumWithoutReplacing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("tampered")) }))
	defer server.Close()
	root := t.TempDir()
	_, err := ensureQshell(context.Background(), root, "darwin-amd64", server.URL, "0000000000000000000000000000000000000000000000000000000000000000", server.Client())
	if domain.Code(err) != domain.ChecksumMismatch {
		t.Fatalf("error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "tools", "qshell-2.22.1-darwin-amd64", "qshell")); !os.IsNotExist(statErr) {
		t.Fatalf("tampered binary was installed: %v", statErr)
	}
}

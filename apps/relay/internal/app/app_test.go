package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu-kit/xfer/apps/relay/internal/state"
	"github.com/qiniu-kit/xfer/apps/relay/internal/storage/local"
)

func testApp(t *testing.T) (App, string) {
	t.Helper()
	root := t.TempDir()
	return App{Provider: local.Store{Root: filepath.Join(root, "objects")}, Tasks: state.Store{Dir: filepath.Join(root, "tasks")}, Tmp: filepath.Join(root, "tmp"), MaxWorkingBytes: 1 << 20}, root
}

func TestFileAndDirectoryRoundTrip(t *testing.T) {
	a, root := testApp(t)
	ctx := context.Background()
	file := filepath.Join(root, "空 file.txt")
	if err := os.WriteFile(file, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	put, err := a.Put(ctx, file, "releases/空.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "out.txt")
	get, err := a.Get(ctx, "releases/空.txt", out, false)
	if err != nil {
		t.Fatal(err)
	}
	if get.Digest != put.Digest || get.Status != "succeeded" {
		t.Fatalf("put=%+v get=%+v", put, get)
	}
	b, err := os.ReadFile(out)
	if err != nil || string(b) != "hello" {
		t.Fatalf("output %q %v", b, err)
	}
	dir := filepath.Join(root, "dir")
	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nested", "é.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Put(ctx, dir, "dirs/sample", false); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "restored")
	if _, err := a.Get(ctx, "dirs/sample", dest, false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"empty", "nested/é.txt"} {
		if _, err := os.Stat(filepath.Join(dest, p)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConflictChecksumAndMissing(t *testing.T) {
	a, root := testApp(t)
	ctx := context.Background()
	src := filepath.Join(root, "source")
	os.WriteFile(src, []byte("good"), 0600)
	if _, err := a.Put(ctx, src, "k", false); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(src, []byte("different"), 0600)
	if _, err := a.Put(ctx, src, "k", false); domain.Code(err) != domain.Conflict {
		t.Fatalf("put conflict: %v", err)
	}
	if _, err := a.Put(ctx, src, "k", true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Get(ctx, "missing", filepath.Join(root, "out"), false); domain.Code(err) != domain.NotFound {
		t.Fatalf("missing: %v", err)
	}
	out := filepath.Join(root, "out")
	os.WriteFile(out, []byte("keep"), 0600)
	if _, err := a.Get(ctx, "k", out, false); domain.Code(err) != domain.Conflict {
		t.Fatalf("get conflict: %v", err)
	}
	info, err := a.Provider.Stat(ctx, "k")
	if err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(root, "objects", "blobs", strings.TrimPrefix(info.Manifest.Digest, "sha256:"))
	os.WriteFile(blob, []byte("corrupt!!"), 0600)
	if _, err := a.Get(ctx, "k", out, true); domain.Code(err) != domain.ChecksumMismatch {
		t.Fatalf("checksum: %v", err)
	}
	b, _ := os.ReadFile(out)
	if string(b) != "keep" {
		t.Fatalf("target changed: %q", b)
	}
}

func TestDiskLimitAndInterruptedState(t *testing.T) {
	a, root := testApp(t)
	a.MaxWorkingBytes = 2
	src := filepath.Join(root, "source")
	os.WriteFile(src, []byte("123"), 0600)
	if _, err := a.Put(context.Background(), src, "k", false); domain.Code(err) != domain.DiskLimit {
		t.Fatalf("limit: %v", err)
	}
	a.MaxWorkingBytes = 100
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	task, err := a.Put(ctx, src, "k", false)
	if domain.Code(err) != domain.Interrupted {
		t.Fatalf("interrupt: %v", err)
	}
	stored, err := a.Tasks.Load(task.ID)
	if err != nil || stored.Status != "interrupted" || stored.ErrorCode != domain.Interrupted {
		t.Fatalf("state: %+v %v", stored, err)
	}
	if _, err := a.ResumePut(context.Background(), task.ID, src, "different", false); domain.Code(err) != domain.Conflict {
		t.Fatalf("resume accepted changed input: %v", err)
	}
	resumed, err := a.ResumePut(context.Background(), task.ID, src, "k", false)
	if err != nil || resumed.ID != task.ID || resumed.Status != "succeeded" {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
}

func TestConcurrentGetDoesNotReplaceWinner(t *testing.T) {
	for _, kind := range []string{"file", "directory"} {
		t.Run(kind, func(t *testing.T) {
			a, root := testApp(t)
			ctx := context.Background()
			for _, key := range []string{"first", "second"} {
				src := filepath.Join(root, key)
				file := src
				if kind == "directory" {
					if err := os.Mkdir(src, 0700); err != nil {
						t.Fatal(err)
					}
					file = filepath.Join(src, "content")
				}
				if err := os.WriteFile(file, []byte(key), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := a.Put(ctx, src, key, false); err != nil {
					t.Fatal(err)
				}
			}
			target := filepath.Join(root, "output")
			type result struct {
				key string
				err error
			}
			start, results := make(chan struct{}), make(chan result, 2)
			for _, key := range []string{"first", "second"} {
				go func() {
					<-start
					_, err := a.Get(ctx, key, target, false)
					results <- result{key, err}
				}()
			}
			close(start)
			first, second := <-results, <-results
			if first.err != nil {
				first, second = second, first
			}
			if first.err != nil || domain.Code(second.err) != domain.Conflict {
				t.Fatalf("expected one success and one conflict: %v, %v", first.err, second.err)
			}
			if kind == "directory" {
				target = filepath.Join(target, "content")
			}
			if b, err := os.ReadFile(target); err != nil || string(b) != first.key {
				t.Fatalf("winner %q, output %q: %v", first.key, b, err)
			}
		})
	}
}

func TestPublishRejectsExistingEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	staged, err := os.MkdirTemp(root, "staged-")
	if err != nil {
		t.Fatal(err)
	}
	target, err := os.MkdirTemp(root, "target-")
	if err != nil {
		t.Fatal(err)
	}
	if err := publish(staged, target); domain.Code(err) != domain.Conflict {
		t.Fatalf("expected collision at publish: %v", err)
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatal(err)
	}
}

func TestOverwriteRestoresOriginalOnPublishFailure(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := commit(filepath.Join(root, "missing"), target, true); err == nil {
		t.Fatal("expected publish failure")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "old" {
		t.Fatalf("original not restored: %q, %v", b, err)
	}
}

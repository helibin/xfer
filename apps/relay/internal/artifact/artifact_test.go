package artifact

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

func TestExtractRejectsUnsafeEntries(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind byte
		size int64
	}{{"../escape", tar.TypeReg, 0}, {"/absolute", tar.TypeReg, 0}, {"link", tar.TypeSymlink, 0}, {"device", tar.TypeChar, 0}, {"too-big", tar.TypeReg, 100}} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			w := tar.NewWriter(&b)
			if err := w.WriteHeader(&tar.Header{Name: tc.name, Typeflag: tc.kind, Size: tc.size, Linkname: "../escape"}); err != nil {
				t.Fatal(err)
			}
			if tc.size > 0 {
				w.Write(make([]byte, tc.size))
			}
			w.Close()
			root := t.TempDir()
			file := filepath.Join(root, "a.tar")
			os.WriteFile(file, b.Bytes(), 0600)
			err := Extract(context.Background(), file, filepath.Join(root, "out"), 10)
			if err == nil {
				t.Fatal("unsafe archive accepted")
			}
			if tc.name == "too-big" && domain.Code(err) != domain.DiskLimit {
				t.Fatalf("wrong error: %v", err)
			}
		})
	}
}

func TestPrepareRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	os.WriteFile(target, []byte("x"), 0600)
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	_, _, err := Prepare(context.Background(), link, filepath.Join(root, "tmp"), "k", 1024)
	if domain.Code(err) != domain.InvalidPath {
		t.Fatalf("symlink: %v", err)
	}
}

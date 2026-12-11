package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

func TestCorruptStateAndLock(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	task, err := New("put", "secret-value", "target")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(task); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(s.Dir, task.ID+".json"))
	if string(b) == "" || contains(string(b), "secret-value") {
		t.Fatal("secret leaked")
	}
	h, err := s.Acquire(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Acquire(task.ID); domain.Code(err) != domain.Conflict {
		t.Fatalf("active lock: %v", err)
	}
	if err := s.Save(task); domain.Code(err) != domain.Conflict {
		t.Fatalf("lock: %v", err)
	}
	if err := h.Release(); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(task); err != nil {
		t.Fatalf("released lock: %v", err)
	}
	os.WriteFile(filepath.Join(s.Dir, task.ID+".json"), []byte("bad"), 0600)
	if _, err := s.Load(task.ID); domain.Code(err) != domain.CorruptState {
		t.Fatalf("corrupt: %v", err)
	}
}

func TestAcquireRejectsInvalidIDBeforeCreatingLock(t *testing.T) {
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "tasks")}
	id := "../" + strings.Repeat("a", 29)
	if _, err := s.Acquire(id); domain.Code(err) != domain.InvalidPath {
		t.Fatalf("invalid ID: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, id[3:]+".lock")); !os.IsNotExist(err) {
		t.Fatalf("unexpected lock outside task directory: %v", err)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

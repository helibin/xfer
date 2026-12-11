package state

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu-kit/xfer/apps/relay/internal/lock"
)

type Task struct {
	SchemaVersion int       `json:"schemaVersion"`
	ID            string    `json:"id"`
	Operation     string    `json:"operation"`
	SourceHash    string    `json:"sourceHash"`
	TargetHash    string    `json:"targetHash"`
	Status        string    `json:"status"`
	Bytes         int64     `json:"bytes"`
	Digest        string    `json:"digest,omitempty"`
	ErrorCode     string    `json:"errorCode,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt"`
}
type Store struct{ Dir string }

func New(operation, source, target string) (Task, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return Task{}, domain.E(domain.Internal, "cannot create task ID")
	}
	return Task{SchemaVersion: 1, ID: hex.EncodeToString(b), Operation: operation, SourceHash: hash(source), TargetHash: hash(target), Status: "pending"}, nil
}
func hash(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }
func (t Task) Matches(operation, source, target string) bool {
	return t.Operation == operation && t.SourceHash == hash(source) && t.TargetHash == hash(target) && t.Status != "succeeded"
}

func (s Store) Save(t Task) error {
	h, err := s.Acquire(t.ID)
	if err != nil {
		return err
	}
	defer h.Release()
	return s.saveLocked(t)
}

func (s Store) Acquire(id string) (*lock.Handle, error) {
	if !validID(id) {
		return nil, domain.E(domain.InvalidPath, "invalid task ID")
	}
	h, err := lock.Acquire(filepath.Join(s.Dir, id+".lock"))
	if errors.Is(err, lock.ErrBusy) {
		return nil, domain.E(domain.Conflict, "task is locked")
	}
	if err != nil {
		return nil, domain.E(domain.DiskLimit, "cannot lock task")
	}
	return h, nil
}

func (s Store) SaveLocked(t Task) error {
	return s.saveLocked(t)
}

func (s Store) saveLocked(t Task) error {
	if !validID(t.ID) || t.SchemaVersion != 1 {
		return domain.E(domain.CorruptState, "invalid task")
	}
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return domain.E(domain.DiskLimit, "cannot create task directory")
	}
	t.UpdatedAt = time.Now().UTC()
	b, err := json.Marshal(t)
	if err != nil {
		return domain.E(domain.Internal, "cannot encode task")
	}
	f, err := os.CreateTemp(s.Dir, ".task-*")
	if err != nil {
		return domain.E(domain.DiskLimit, "cannot create task temp file")
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return domain.E(domain.DiskLimit, "cannot write task")
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return domain.E(domain.DiskLimit, "cannot sync task")
	}
	if err = f.Close(); err != nil {
		return domain.E(domain.DiskLimit, "cannot close task")
	}
	if err = os.Rename(f.Name(), filepath.Join(s.Dir, t.ID+".json")); err != nil {
		return domain.E(domain.DiskLimit, "cannot commit task")
	}
	return nil
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' && c < 'a' || c > 'f' {
			return false
		}
	}
	return true
}

func (s Store) Load(id string) (Task, error) {
	if !validID(id) {
		return Task{}, domain.E(domain.InvalidPath, "invalid task ID")
	}
	b, err := os.ReadFile(filepath.Join(s.Dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return Task{}, domain.E(domain.NotFound, "task not found")
	}
	if err != nil {
		return Task{}, domain.E(domain.Internal, "cannot read task")
	}
	var t Task
	if json.Unmarshal(b, &t) != nil || t.SchemaVersion != 1 || t.ID != id || !validTask(t) {
		return Task{}, domain.E(domain.CorruptState, "invalid task state")
	}
	return t, nil
}

func validTask(t Task) bool {
	if t.Operation != "put" && t.Operation != "get" {
		return false
	}
	if len(t.SourceHash) != 64 || len(t.TargetHash) != 64 || t.Bytes < 0 {
		return false
	}
	if _, err := hex.DecodeString(t.SourceHash); err != nil {
		return false
	}
	if _, err := hex.DecodeString(t.TargetHash); err != nil {
		return false
	}
	switch t.Status {
	case "pending", "running", "verifying", "committing", "failed", "interrupted", "succeeded":
		return true
	}
	return false
}

func (s Store) List() ([]Task, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Task{}, nil
	}
	if err != nil {
		return nil, domain.E(domain.Internal, "cannot list tasks")
	}
	tasks := []Task{}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		t, err := s.Load(e.Name()[:len(e.Name())-5])
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, nil
}

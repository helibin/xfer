package lock

import (
	"errors"
	"os"
	"path/filepath"
)

type Handle struct{ file *os.File }

var ErrBusy = errors.New("lock is held")

func Acquire(path string) (*Handle, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := acquire(f); err != nil {
		f.Close()
		if busy(err) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return &Handle{file: f}, nil
}

func (h *Handle) Release() error {
	if h == nil || h.file == nil {
		return nil
	}
	err := release(h.file)
	closeErr := h.file.Close()
	h.file = nil
	if err != nil {
		return err
	}
	return closeErr
}

//go:build windows

package lock

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	lockFileEx   = kernel32.NewProc("LockFileEx")
	unlockFileEx = kernel32.NewProc("UnlockFileEx")
)

const lockFileFailImmediately = 0x1
const lockFileExclusiveLock = 0x2

func acquire(f *os.File) error {
	o := new(syscall.Overlapped)
	r, _, e := lockFileEx.Call(uintptr(f.Fd()), lockFileExclusiveLock|lockFileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(o)))
	if r == 0 {
		return e
	}
	return nil
}
func release(f *os.File) error {
	o := new(syscall.Overlapped)
	r, _, e := unlockFileEx.Call(uintptr(f.Fd()), 0, 1, 0, uintptr(unsafe.Pointer(o)))
	if r == 0 {
		return e
	}
	return nil
}
func busy(err error) bool {
	if e, ok := err.(syscall.Errno); ok {
		return e == 33
	}
	return false
}

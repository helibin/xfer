package lock

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestActiveProcessExclusionAndKilledChildRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.lock")
	h, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := Acquire(path); err == nil {
		other.Release()
		t.Fatal("active lock was not excluded")
	}
	if err := h.Release(); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestLockHelperProcess", "--")
	cmd.Env = append(os.Environ(), "XFER_LOCK_HELPER=1", "XFER_LOCK_PATH="+path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(stdout)
	ready := make(chan bool, 1)
	go func() { ready <- scanner.Scan() }()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("helper did not acquire lock")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper timeout")
	}
	if h, err := Acquire(path); err == nil {
		h.Release()
		t.Fatal("child lock was not excluded")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	for i := 0; i < 50; i++ {
		if h, err := Acquire(path); err == nil {
			h.Release()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("lock was not released after child termination")
}

func TestLockHelperProcess(t *testing.T) {
	if os.Getenv("XFER_LOCK_HELPER") != "1" {
		return
	}
	h, err := Acquire(os.Getenv("XFER_LOCK_PATH"))
	if err != nil {
		os.Exit(2)
	}
	defer h.Release()
	os.Stdout.WriteString("ready\n")
	os.Stdout.Sync()
	select {}
}

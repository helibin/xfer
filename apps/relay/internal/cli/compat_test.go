package cli

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowInit(t *testing.T) {
	oldEnsure := ensureQshell
	ensureQshell = func(context.Context, string) (string, error) { return "/tmp/qshell", nil }
	t.Cleanup(func() { ensureQshell = oldEnsure })
	home := t.TempDir()
	path := filepath.Join(home, "workflow.json")
	var out bytes.Buffer
	run := func(keys string) error {
		return runWorkflowWizard(context.Background(), bufio.NewReader(strings.NewReader(keys)), &out, path)
	}
	if err := run("\x1b[B\r"); err == nil || !os.IsNotExist(statError(path)) {
		t.Fatalf("cancel menu: %v", err)
	}
	if err := run("\x1b[B\x1b[A\rfake-access\rfake-secret\rmy-bucket\r\r\r"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "fake-access") || strings.Contains(out.String(), "fake-secret") {
		t.Fatal("credentials echoed")
	}
	cfg, err := readWorkflowConfig(path)
	if err != nil || cfg.AccessKey != "fake-access" || cfg.SecretKey != "fake-secret" || cfg.Bucket != "my-bucket" || cfg.Prefix != "xfer" {
		t.Fatal("wizard did not persist the expected settings", err)
	}
	if err := run("\r\x03"); err == nil {
		t.Fatal("interrupted credential input succeeded")
	}
	if got, err := readWorkflowConfig(path); err != nil || got != cfg {
		t.Fatal("cancel changed the existing configuration", err)
	}
}

func statError(path string) error {
	_, err := os.Stat(path)
	return err
}

func TestWorkflowDirectoryPreparesQshell(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XFER_HOME", home)
	t.Setenv("XFER_QSHELL", "")
	t.Setenv("PATH", home)
	qshell := filepath.Join(home, "managed-qshell")
	if err := os.WriteFile(qshell, []byte("#!/bin/sh\nif [ \"$1\" = listbucket2 ]; then while [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then shift; : > \"$1\"; break; fi; shift; done; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	oldEnsure := ensureQshell
	prepared := false
	ensureQshell = func(context.Context, string) (string, error) { prepared = true; return qshell, nil }
	t.Cleanup(func() { ensureQshell = oldEnsure })
	if err := writeWorkflowConfig(filepath.Join(home, "workflow.json"), workflowConfig{Provider: "qiniu", AccessKey: "fake-ak", SecretKey: "fake-sk", Bucket: "test", Prefix: "scope"}); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := Run(context.Background(), []string{"download", filepath.Join(home, "received")}, &out, &stderr)
	if !prepared || code != 1 || !strings.Contains(stderr.String(), "NOT_FOUND") {
		t.Fatalf("managed qshell not used for directory receive: prepared=%v code=%d stderr=%s", prepared, code, stderr.String())
	}
}

func TestWorkflowCleanup(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("Bash compatibility backend required")
	}
	for _, tc := range []struct {
		mode         string
		code         int
		pull, remove bool
	}{{"downloaded", 0, true, true}, {"cached", 0, false, false}, {"partial", 1, true, false}, {"failed", 1, true, false}, {"keep", 0, true, false}, {"retagged", 0, true, false}} {
		t.Run(tc.mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("XFER_HOME", home)
			t.Setenv("TEST_MODE", tc.mode)
			t.Setenv("TRACE", filepath.Join(home, "trace"))
			t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
			write := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(home, name), []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(home)
			write(".env", "exit 99\n")
			t.Setenv("DELETE_LOCAL_AFTER_UPLOAD", "1")
			if tc.mode == "keep" {
				t.Setenv("DELETE_LOCAL_AFTER_UPLOAD", "0")
			}
			write("docker", `#!/usr/bin/env bash
case "$1 $2" in
  'image inspect')
    if [ "$3" = --format ]; then
      if [ "$TEST_MODE" = retagged ] && [ -f "$TRACE.newtag" ]; then echo sha256:new; else echo sha256:original; fi
    else
      [ "$TEST_MODE" = cached ]
    fi ;;
  'image rm') printf 'remove %s\n' "$*" >> "$TRACE" ;;
  'save -o') touch "$3" ;;
  'push harbor.invalid/relay/docker/nginx:alpine') echo harbor-ok >> "$TRACE" ;;
  *) if [ "$1" = pull ]; then echo pull >> "$TRACE"; elif [ "$1" = load ]; then if [ $# = 1 ]; then cat >/dev/null; fi; fi ;;
esac
`)
			write("qshell", `#!/usr/bin/env bash
case "$1" in
  qdownload2)
    for arg in "$@"; do
      case "$arg" in
        --prefix=mirror/images/docker/nginx/) echo download-ok >> "$TRACE" ;;
      esac
    done ;;
  qupload2)
    echo upload >> "$TRACE"
    if [ "$TEST_MODE" = failed ]; then exit 1; fi
    if [ "$TEST_MODE" = retagged ]; then touch "$TRACE.newtag"; fi
    for arg in "$@"; do
      case "$arg" in
        --key-prefix=mirror/images/) echo prefix-ok >> "$TRACE" ;;
        --failure-list=*) if [ "$TEST_MODE" = partial ]; then echo object > "${arg#*=}"; fi ;;
      esac
    done ;;
esac
exit 0
`)
			write("tar", "#!/bin/sh\nexit 0\n")
			write("zstd", `#!/usr/bin/env bash
for arg in "$@"; do
  if [ "${output:-}" = 1 ]; then touch "$arg"; exit; fi
  if [ "$arg" = -o ]; then output=1; fi
done
exit 0
`)
			var out, stderr bytes.Buffer
			if err := writeWorkflowConfig(filepath.Join(home, "workflow.json"), workflowConfig{
				Provider: "qiniu", AccessKey: "fake-ak", SecretKey: "fake-sk", Bucket: "test", Prefix: "mirror",
				HarborRegistry: "harbor.invalid", HarborProject: "relay",
			}); err != nil {
				t.Fatal(err)
			}
			stderr.Reset()
			if code := Run(context.Background(), []string{"upload", "nginx:alpine"}, &out, &stderr); code != tc.code {
				t.Fatalf("upload %d, want %d: %s\n%s", code, tc.code, out.String(), stderr.String())
			}
			trace, err := os.ReadFile(filepath.Join(home, "trace"))
			if err != nil || bytes.Contains(trace, []byte("pull\n")) != tc.pull || bytes.Contains(trace, []byte("remove image rm --no-prune docker.io/library/nginx:alpine\n")) != tc.remove {
				t.Fatalf("unexpected trace: %s (%v)", trace, err)
			}
			if tc.mode != "failed" && !bytes.Contains(trace, []byte("prefix-ok\n")) {
				t.Fatalf("old key prefix not used: %s", trace)
			}
			if tc.mode == "cached" {
				for _, args := range [][]string{{"download", "prefix", "mirror/images/docker/nginx/", filepath.Join(home, "download here")}, {"harbor", "nginx:alpine"}} {
					if code := Run(context.Background(), args, &out, &stderr); code != 0 {
						t.Fatalf("%v: exit %d: %s", args, code, stderr.String())
					}
				}
				trace, err := os.ReadFile(filepath.Join(home, "trace"))
				if err != nil || !bytes.Contains(trace, []byte("download-ok\n")) || !bytes.Contains(trace, []byte("harbor-ok\n")) {
					t.Fatalf("download prefix and Harbor target not preserved: %s, %v", trace, err)
				}
			}
		})
	}
}

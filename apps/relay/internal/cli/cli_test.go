package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

func TestVersionWithoutConfigAndRedactedShow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XFER_HOME", home)
	var out, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"version", "--json"}, &out, &stderr); code != 0 || !strings.Contains(out.String(), `"schemaVersion":1`) {
		t.Fatalf("version: code=%d out=%q err=%q", code, out.String(), stderr.String())
	}
	config := "version: 1\ncurrentProfile: default\nprofiles:\n  default:\n    storage: local\n    maxWorkingBytes: 1024\nstorages:\n  local:\n    type: local\n    credentialRef: env:XFER_SECRET\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XFER_SECRET", "do-not-print-this")
	out.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"config", "show", "--json"}, &out, &stderr); code != 0 {
		t.Fatalf("show: code=%d err=%q", code, stderr.String())
	}
	if strings.Contains(out.String(), "XFER_SECRET") || strings.Contains(out.String(), "do-not-print-this") || !strings.Contains(out.String(), "[REDACTED]") {
		t.Fatalf("redaction: %q", out.String())
	}
}

func TestFailureDoesNotPrintRawPath(t *testing.T) {
	err := &os.PathError{Op: "open", Path: "signed?token=do-not-print", Err: os.ErrPermission}
	var out, stderr bytes.Buffer
	if code := fail(err, false, &out, &stderr, ""); code != 1 || stderr.String() != domain.Internal+"\n" {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestKodoConfigDoesNotRequireCredentialsUntilTransfer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XFER_HOME", home)
	t.Setenv("XFER_FAKE_AK", "")
	t.Setenv("XFER_FAKE_SK", "")
	config := `version: 1
currentProfile: test
profiles:
  test: {storage: relay, maxWorkingBytes: 1048576}
storages:
  relay:
    type: qiniu
    bucket: test-bucket
    prefix: xfer/test
    downloadOrigin: https://example.invalid
    accessKeyRef: env:XFER_FAKE_AK
    secretKeyRef: env:XFER_FAKE_SK
`
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{{[]string{"doctor"}, `"status":"succeeded"`}, {[]string{"config", "show"}, `"secretKeyRef":"[REDACTED]"`},
		{[]string{"get", "sample", "-o", "out"}, domain.AuthFailed},
		{[]string{"put", "sample", "--key", "sample", "--overwrite"}, domain.UnsupportedCapability},
		{[]string{"task", "resume", "sample"}, domain.UnsupportedCapability}} {
		var out, stderr bytes.Buffer
		Run(context.Background(), append(tt.args, "--json"), &out, &stderr)
		if !strings.Contains(out.String(), tt.want) || strings.Contains(out.String()+stderr.String(), "XFER_FAKE_") {
			t.Fatalf("%v: %q %q", tt.args, out.String(), stderr.String())
		}
	}
}

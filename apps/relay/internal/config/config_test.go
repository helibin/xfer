package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
)

func TestStrictConfigAndCredentialRedaction(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	good := "version: 1\ncurrentProfile: default\nprofiles:\n  default:\n    storage: local\n    maxWorkingBytes: 1024\nstorages:\n  local:\n    type: local\n    credentialRef: env:XFER_TEST_SECRET\n"
	os.WriteFile(file, []byte(good), 0600)
	t.Setenv("XFER_TEST_SECRET", "very-secret-value")
	cfg, _, err := Load(file, "")
	if err != nil {
		t.Fatal(err)
	}
	value, err := ResolveCredential(cfg.Storages["local"].CredentialRef)
	if err != nil || value != "very-secret-value" {
		t.Fatalf("credential: %v", err)
	}
	redacted := Redacted(cfg)
	if redacted.Storages["local"].CredentialRef != "[REDACTED]" {
		t.Fatal("credential reference exposed")
	}
	for _, bad := range []string{strings.Replace(good, "maxWorkingBytes", "maxWorkingByte", 1), good + "---\nversion: 1\n", strings.Replace(good, "env:XFER_TEST_SECRET", "literal-secret", 1)} {
		os.WriteFile(file, []byte(bad), 0600)
		if _, _, err := Load(file, ""); domain.Code(err) != domain.InvalidConfig {
			t.Fatalf("accepted invalid config: %v", err)
		}
	}
}

func TestXferHomeAndProfileOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XFER_HOME", home)
	p, err := ResolvePaths()
	if err != nil || p != paths(home, home, home) {
		t.Fatalf("paths: %+v %v", p, err)
	}
	t.Setenv("XFER_HOME", "relative")
	if _, err := ResolvePaths(); domain.Code(err) != domain.InvalidConfig {
		t.Fatalf("relative home: %v", err)
	}
	if err := os.WriteFile(p.Config, []byte("profiles:\n  ci:\n    storage: local\n    maxWorkingBytes: 2048\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, profile, err := Load(p.Config, "ci"); err != nil || profile.MaxWorkingBytes != 2048 {
		t.Fatalf("profile: %+v %v", profile, err)
	}
}

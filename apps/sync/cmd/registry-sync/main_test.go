package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"registry-sync/internal/config"
	"registry-sync/internal/service"
)

func TestStorageFailureLogDoesNotExposePath(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "private-path-fixture")
	if err := os.WriteFile(blocked, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := service.Open(t.Context(), &config.Config{Storage: config.Storage{Path: filepath.Join(blocked, "queue.db")}}, nil, nil)
	if err == nil {
		t.Fatal("opened database under a regular file")
	}
	var out bytes.Buffer
	logCommandError(slog.New(slog.NewJSONHandler(&out, nil)), err)
	var entry map[string]any
	if err := json.Unmarshal(out.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["reason"] != "storage_initialization_failed" || entry["field"] != "STORAGE.PATH" || entry["error"] != "cannot create data directory" || strings.Contains(out.String(), "private-path-fixture") {
		t.Fatalf("unexpected diagnostic: %s", out.String())
	}
}

func TestCommandFailureDiagnostics(t *testing.T) {
	if os.Getenv("REGISTRY_SYNC_TEST_COMMAND_PROCESS") == "1" {
		os.Args = []string{"registry-sync", "check"}
		main()
		return
	}
	raw, err := os.ReadFile("../../deploy/config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"METRICS_TOKEN": "metrics-private-fixture", "ADMIN_TOKEN": "admin-private-fixture", "HUB_TOKEN": "webhook-private-fixture",
		"HUB_USERNAME": "private-user-fixture", "HUB_PASSWORD": "private-password-fixture", "ACR_USERNAME": "private-user-fixture", "ACR_PASSWORD": "private-password-fixture", "TCR_USERNAME": "private-user-fixture", "TCR_PASSWORD": "private-password-fixture",
		"FEISHU_WEBHOOK_URL": "https://feishu.fixture/hooks/private-url-fixture?token=private-query-fixture", "FEISHU_SIGNING_SECRET": "private-signing-fixture",
		"DINGTALK_WEBHOOK_URL": "https://ding.fixture/hooks/private-url-fixture", "DINGTALK_SIGNING_SECRET": "private-signing-fixture",
	} {
		t.Setenv(key, value)
	}
	for _, tc := range []struct {
		name, old, replacement, env, value, field, message string
	}{
		{name: "missing DingTalk signing reference", old: "    SIGNING_SECRET_ENV: DINGTALK_SIGNING_SECRET\n", field: "CHANNELS[1].SIGNING_SECRET_ENV", message: "required field is missing"},
		{name: "configured Feishu signing secret missing", env: "FEISHU_SIGNING_SECRET", field: "CHANNELS[0].SIGNING_SECRET_ENV", message: "referenced environment variable is missing or empty"},
		{name: "empty Feishu signing reference", old: "SIGNING_SECRET_ENV: FEISHU_SIGNING_SECRET", replacement: "SIGNING_SECRET_ENV: \"\"", field: "CHANNELS[0].SIGNING_SECRET_ENV", message: "required field is missing"},
		{name: "missing password", env: "ACR_PASSWORD", field: "TARGETS[0].PASSWORD_ENV", message: "referenced environment variable is missing or empty"},
		{name: "blank password", env: "ACR_PASSWORD", value: " \t ", field: "TARGETS[0].PASSWORD_ENV", message: "referenced environment variable is missing or empty"},
		{name: "missing password reference", old: "    PASSWORD_ENV: ACR_PASSWORD\n", field: "TARGETS[0].PASSWORD_ENV", message: "required field is missing"},
		{name: "missing webhook token", env: "HUB_TOKEN", field: "SOURCES[0].PROVIDERS[0].WEBHOOK_TOKEN_ENV", message: "referenced environment variable is missing or empty"},
		{name: "syntactically valid plaintext password", old: "PASSWORD_ENV: ACR_PASSWORD", replacement: "PASSWORD_ENV: ClearlySyntheticPassword42", field: "TARGETS[0].PASSWORD_ENV", message: "referenced environment variable is missing or empty"},
		{name: "invalid reference", old: "FEISHU_SIGNING_SECRET", replacement: "https://private-url-fixture/?token=private-query-fixture", field: "CHANNELS[0].SIGNING_SECRET_ENV", message: "must name an environment variable"},
		{name: "invalid webhook", env: "FEISHU_WEBHOOK_URL", value: "http://private-url-fixture/?token=private-query-fixture", field: "CHANNELS[0].WEBHOOK_ENV", message: "environment variable must contain a valid HTTPS webhook URL"},
		{name: "invalid bearer token", env: "ADMIN_TOKEN", value: "Bearer private-token-fixture", field: "HTTP.ADMIN_TOKEN_ENV", message: "environment variable must contain a valid bearer token"},
		{name: "duplicate bearer token", env: "ADMIN_TOKEN", value: "metrics-private-fixture", field: "HTTP.ADMIN_TOKEN_ENV", message: "bearer token must be distinct from other configured tokens"},
		{name: "endpoint credentials", old: "hub.example.invalid", replacement: "private-user-fixture:private-password-fixture@host/path", field: "SOURCES[0].REGISTRY", message: "must be a registry host"},
		{name: "worker count", old: "SYNC: 4", replacement: "SYNC: 0", field: "WORKERS.SYNC", message: "must be greater than zero"},
		{name: "invalid target reference", old: "TARGET: acr", replacement: "TARGET: nonexistent", field: "POLICIES[0].DESTINATIONS[0].TARGET", message: "must reference a configured target"},
		{name: "invalid repository glob", old: "work/**", replacement: "work/a**", field: "POLICIES[0].REPOSITORIES[0]", message: "invalid repository glob"},
		{name: "YAML duration", old: "TASK_TIMEOUT: 30m", replacement: "TASK_TIMEOUT: private-password-fixture", field: "WORKERS.TASK_TIMEOUT", message: "invalid value type or format (line "},
		{name: "YAML inline registry type", old: "REGISTRY: hub.example.invalid", replacement: "REGISTRY: hub.example.invalid\n    TEST_ONLY_HTTP: private-password-fixture", field: "SOURCES[0].TEST_ONLY_HTTP", message: "invalid value type or format (line "},
		{name: "YAML unknown secret key", old: "HTTP:\n", replacement: "HTTP:\n  private-password-fixture: private-signing-fixture\n", field: "HTTP", message: "unknown configuration field (line "},
		{name: "YAML duplicate key", old: "HTTP:\n", replacement: "HTTP:\n  LISTEN: private-password-fixture\n", field: "HTTP.LISTEN", message: "duplicate configuration field (line "},
		{name: "YAML custom tag", old: "METRICS_TOKEN_ENV: METRICS_TOKEN", replacement: "METRICS_TOKEN_ENV: !private-signing-fixture METRICS_TOKEN", field: "HTTP.METRICS_TOKEN_ENV", message: "unsupported YAML tag (line "},
		{name: "YAML nonstring key", old: "HTTP:\n", replacement: "HTTP:\n  42: private-password-fixture\n", field: "HTTP", message: "configuration keys must be plain strings (line "},
		{name: "YAML syntax", old: "HTTP:\n", replacement: "HTTP: [private-password-fixture\n", message: "invalid configuration YAML"},
		{name: "YAML null", old: "SIGNING_SECRET_ENV: FEISHU_SIGNING_SECRET", replacement: "SIGNING_SECRET_ENV: null", field: "CHANNELS[0].SIGNING_SECRET_ENV", message: "aliases, merge keys and nulls are forbidden"},
		{name: "YAML alias", old: "WEBHOOK_ENV: FEISHU_WEBHOOK_URL\n    SIGNING_SECRET_ENV: FEISHU_SIGNING_SECRET", replacement: "WEBHOOK_ENV: &ref FEISHU_WEBHOOK_URL\n    SIGNING_SECRET_ENV: *ref", field: "CHANNELS[0].SIGNING_SECRET_ENV", message: "aliases, merge keys and nulls are forbidden"},
		{name: "YAML multiple documents", old: "NOTIFY: [releases]\n", replacement: "NOTIFY: [releases]\n\n---\nprivate-password-fixture", message: "configuration must contain one YAML document"},
		{name: "unreadable file", message: "configuration file does not exist", field: "REGISTRY_SYNC_CONFIG"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := string(raw)
			if tc.old != "" {
				if !strings.Contains(doc, tc.old) {
					t.Fatalf("fixture no longer contains %q", tc.old)
				}
				doc = strings.Replace(doc, tc.old, tc.replacement, 1)
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			if tc.name != "unreadable file" {
				if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("REGISTRY_SYNC_CONFIG", path)
			t.Setenv("REGISTRY_SYNC_TEST_COMMAND_PROCESS", "1")
			if tc.env != "" {
				t.Setenv(tc.env, tc.value)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestCommandFailureDiagnostics$")
			if tc.name == "missing password" {
				for _, env := range os.Environ() {
					if !strings.HasPrefix(env, "ACR_PASSWORD=") {
						cmd.Env = append(cmd.Env, env)
					}
				}
			}
			out, err := cmd.CombinedOutput()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
				t.Fatalf("expected command exit 1, got %v: %s", err, out)
			}
			var entry map[string]any
			if err := json.Unmarshal(out, &entry); err != nil {
				t.Fatalf("expected one JSON log: %v: %s", err, out)
			}
			message, _ := entry["error"].(string)
			field, _ := entry["field"].(string)
			if entry["level"] != "ERROR" || entry["msg"] != "command_failed" || entry["reason"] != "invalid_configuration" || field != tc.field || !strings.Contains(message, tc.message) {
				t.Fatalf("unexpected diagnostic: %s", out)
			}
			for _, secret := range []string{"ClearlySyntheticPassword42", "metrics-private-fixture", "admin-private-fixture", "webhook-private-fixture", "private-user-fixture", "private-password-fixture", "private-token-fixture", "private-url-fixture", "private-query-fixture", "private-signing-fixture"} {
				if strings.Contains(string(out), secret) {
					t.Fatalf("credential fixture leaked in log: %s", out)
				}
			}
		})
	}
}

func TestBackupIncludesCommittedWALAndRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "queue.db")
	dst := filepath.Join(dir, "restore.db")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE probe (value TEXT); INSERT INTO probe VALUES ('committed')"); err != nil {
		t.Fatal(err)
	}
	if err = backup(context.Background(), src, dst); err != nil {
		t.Fatal(err)
	}
	restored, err := sql.Open("sqlite", dst)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var value string
	if err = restored.QueryRow("SELECT value FROM probe").Scan(&value); err != nil || value != "committed" {
		t.Fatalf("restore: %q %v", value, err)
	}
	if err = backup(context.Background(), src, dst); err == nil {
		t.Fatal("overwrote backup")
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatal("backup permissions")
	}
}

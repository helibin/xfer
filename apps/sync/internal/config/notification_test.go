package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotificationConfiguration(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"METRICS_TOKEN": "metrics-fixture", "ADMIN_TOKEN": "admin-fixture", "HUB_TOKEN": "webhook-fixture",
		"HUB_USERNAME": "fixture", "HUB_PASSWORD": "fixture", "ACR_USERNAME": "fixture", "ACR_PASSWORD": "fixture", "TCR_USERNAME": "fixture", "TCR_PASSWORD": "fixture",
		"FEISHU_WEBHOOK_URL": "https://feishu.fixture/hooks/test", "FEISHU_SIGNING_SECRET": "fixture", "DINGTALK_WEBHOOK_URL": "https://ding.fixture/hooks/test", "DINGTALK_SIGNING_SECRET": "fixture",
	} {
		t.Setenv(key, value)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	// Strip example presentation settings to exercise a pre-existing deployment.
	doc := string(raw)
	var lines []string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "    STYLE:") || strings.HasPrefix(line, "    FORMAT:") || strings.HasPrefix(line, "    LANGUAGE:") || strings.HasPrefix(line, "    TIMEZONE:") {
			continue
		}
		lines = append(lines, line)
	}
	doc = strings.Join(lines, "\n")
	load := func(settings string) (*Config, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(strings.Replace(doc, "    TYPE: feishu\n", "    TYPE: feishu\n"+settings, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		return Load(path)
	}
	legacy, err := load("")
	if err != nil {
		t.Fatal(err)
	}
	ch := legacy.Channels[0]
	if ch.Style != "standard" || ch.Format != "native" || ch.Language != "zh-CN" || ch.Timezone != "UTC" {
		t.Fatalf("legacy defaults: %+v", ch)
	}
	settings := "    STYLE: detailed\n    FORMAT: text\n    LANGUAGE: en-US\n    TIMEZONE: Asia/Shanghai\n    SOURCE_URLS: {hub: 'https://hub.example.invalid'}\n    TARGET_URLS: {acr: 'https://cr.console.aliyun.com/'}\n"
	updated, err := load(settings)
	if err != nil || Revision(updated) != Revision(legacy) {
		t.Fatalf("presentation changed sync revision: %v", err)
	}
	for _, tc := range []struct{ settings, field string }{
		{"    STYLE: \"\"\n", "STYLE"},
		{"    FORMAT: \"\"\n", "FORMAT"},
		{"    LANGUAGE: \"\"\n", "LANGUAGE"},
		{"    TIMEZONE: \"\"\n", "TIMEZONE"},
		{"    TIMEZONE: Local\n", "TIMEZONE"},
		{"    STYLE: secret-fixture\n", "STYLE"},
		{"    FORMAT: secret-fixture\n", "FORMAT"},
		{"    LANGUAGE: secret-fixture\n", "LANGUAGE"},
		{"    TIMEZONE: secret-fixture\n", "TIMEZONE"},
		{"    SOURCE_URLS: {unknown: 'https://example.invalid'}\n", "SOURCE_URLS"},
		{"    TARGET_URLS: {acr: 'http://example.invalid'}\n", "TARGET_URLS"},
		{"    TARGET_URLS: {acr: 'https://user:secret-fixture@example.invalid'}\n", "TARGET_URLS"},
		{"    SOURCE_URLS: {hub: 'https://example.invalid?token=secret-fixture'}\n", "SOURCE_URLS"},
		{"    TARGET_URLS: {acr: 'https://example.invalid/#secret-fixture'}\n", "TARGET_URLS"},
		{"    TARGET_URLS: {acr: 'https://example.invalid/#'}\n", "TARGET_URLS"},
		{"    TARGET_URLS: {acr: 'https://example.invalid/webhook/secret-fixture'}\n", "TARGET_URLS"},
	} {
		_, err := load(tc.settings)
		var diagnostic *Error
		if !errors.As(err, &diagnostic) || diagnostic.Field != "CHANNELS[0]."+tc.field || strings.Contains(err.Error(), "secret-fixture") {
			t.Fatalf("wrong or unsafe diagnostic: %v", err)
		}
	}
	t.Setenv("FEISHU_WEBHOOK_URL", "https://notify.fixture/custom/secret-fixture")
	_, err = load("    TARGET_URLS: {acr: 'https://NOTIFY.fixture:443/custom/%73ecret-fixture/'}\n")
	var diagnostic *Error
	if !errors.As(err, &diagnostic) || diagnostic.Field != "CHANNELS[0].TARGET_URLS" || strings.Contains(err.Error(), "secret-fixture") {
		t.Fatalf("webhook credential link accepted or leaked: %v", err)
	}
}

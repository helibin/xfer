package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAndValidateExample(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"METRICS_TOKEN": "metrics-fixture", "ADMIN_TOKEN": "admin-fixture", "HUB_TOKEN": "zot-fixture",
		"HUB_USERNAME": "zot", "HUB_PASSWORD": "fixture", "ACR_USERNAME": "acr", "ACR_PASSWORD": "fixture", "TCR_USERNAME": "tcr", "TCR_PASSWORD": "fixture",
		"FEISHU_WEBHOOK_URL": "https://feishu.fixture/hooks/test", "FEISHU_SIGNING_SECRET": "fixture", "DINGTALK_WEBHOOK_URL": "https://ding.fixture/hooks/test", "DINGTALK_SIGNING_SECRET": "fixture",
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	load := func(doc string) (*Config, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		return Load(path)
	}
	doc := string(raw)
	c, err := load(doc)
	if err != nil {
		t.Fatal(err)
	}
	if c.Reconcile.Enabled {
		t.Fatal("explicitly disabled reconciliation was enabled")
	}
	legacyDoc := doc
	for short, previous := range map[string]string{
		"METRICS_TOKEN": "REGISTRY_SYNC_METRICS_TOKEN",
		"ADMIN_TOKEN":   "REGISTRY_SYNC_ADMIN_TOKEN",
		"HUB_TOKEN":     "ZOT_WEBHOOK_TOKEN",
	} {
		t.Setenv(previous, env[short])
		legacyDoc = strings.ReplaceAll(legacyDoc, ": "+short+"\n", ": "+previous+"\n")
	}
	legacyNames, err := load(legacyDoc)
	if err != nil || Revision(legacyNames) != Revision(c) {
		t.Fatalf("token environment names must remain configurable without changing policy revision: %v", err)
	}
	legacy, err := load(strings.Replace(doc, "  ENABLED: false\n", "", 1))
	if err != nil || !legacy.Reconcile.Enabled {
		t.Fatalf("omitted reconciliation switch must retain legacy behavior: %v", err)
	}
	if Revision(legacy) != Revision(c) {
		t.Fatal("reconciliation switch changed policy revision")
	}
	const client = "  API_CLIENTS:\n    - ID: observer\n      TOKEN_ENV: TASK_CLIENT_TOKEN\n      PERMISSIONS: [tasks:read, tasks:retry]\n"
	t.Setenv("TASK_CLIENT_TOKEN", "api-fixture-secret")
	t.Setenv("TASK_CLIENT_TOKEN_2", "second-api-fixture-secret")
	t.Setenv("TASK_CLIENT_TOKEN_ALIAS", env["ADMIN_TOKEN"])
	withClients := func(clientYAML string) string { return strings.Replace(doc, "HTTP:\n", "HTTP:\n"+clientYAML, 1) }
	configured, err := load(withClients(client))
	if err != nil {
		t.Fatal(err)
	}
	if len(configured.HTTP.APIClients) != 1 || configured.HTTP.APIClients[0].ID != "observer" || len(configured.HTTP.APIClients[0].Permissions) != 2 || Revision(configured) != Revision(c) {
		t.Fatalf("unexpected API client config or policy revision: %+v", configured.HTTP.APIClients)
	}
	for _, tc := range []struct{ name, yaml, field string }{
		{"reserved ID", strings.ReplaceAll(client, "observer", "admin"), "[0].ID"},
		{"invalid ID", strings.ReplaceAll(client, "observer", "invalid.ID"), "[0].ID"},
		{"duplicate ID", client + strings.ReplaceAll(strings.TrimPrefix(client, "  API_CLIENTS:\n"), "TASK_CLIENT_TOKEN", "TASK_CLIENT_TOKEN_2"), "[1].ID"},
		{"missing token", strings.ReplaceAll(client, "TASK_CLIENT_TOKEN", "PASTED_FIXTURE_SECRET"), "[0].TOKEN_ENV"},
		{"admin token reuse", strings.ReplaceAll(client, "TASK_CLIENT_TOKEN", "ADMIN_TOKEN"), "[0].TOKEN_ENV"},
		{"same token via different env", strings.ReplaceAll(client, "TASK_CLIENT_TOKEN", "TASK_CLIENT_TOKEN_ALIAS"), "[0].TOKEN_ENV"},
		{"metrics token reuse", strings.ReplaceAll(client, "TASK_CLIENT_TOKEN", "METRICS_TOKEN"), "[0].TOKEN_ENV"},
		{"webhook token reuse", strings.ReplaceAll(client, "TASK_CLIENT_TOKEN", "HUB_TOKEN"), "[0].TOKEN_ENV"},
		{"client token reuse", client + strings.ReplaceAll(strings.TrimPrefix(client, "  API_CLIENTS:\n"), "observer", "operator"), "[1].TOKEN_ENV"},
		{"no permissions", strings.ReplaceAll(client, "[tasks:read, tasks:retry]", "[]"), "[0].PERMISSIONS"},
		{"unknown permission", strings.ReplaceAll(client, "tasks:retry", "api-fixture-secret"), "[0].PERMISSIONS[1]"},
		{"duplicate permission", strings.ReplaceAll(client, "tasks:retry", "tasks:read"), "[0].PERMISSIONS[1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(withClients(tc.yaml))
			var diagnostic *Error
			if !errors.As(err, &diagnostic) || diagnostic.Field != "HTTP.API_CLIENTS"+tc.field || strings.Contains(err.Error(), "api-fixture-secret") || strings.Contains(err.Error(), "PASTED_FIXTURE_SECRET") {
				t.Fatalf("wrong or unsafe config error: %v", err)
			}
		})
	}
	old := Revision(c)
	t.Setenv("HUB_PASSWORD", "fixture-rotated")
	c, err = load(doc)
	if err != nil || Revision(c) != old {
		t.Fatalf("secret rotation changed policy revision: %v", err)
	}
	if _, err := load(strings.Replace(doc, "    SIGNING_SECRET_ENV: FEISHU_SIGNING_SECRET\n", "", 1)); err != nil {
		t.Fatalf("unsigned Feishu channel rejected: %v", err)
	}
	for name, invalid := range map[string]string{
		"unknown":                  doc + "UNSUPPORTED: true\n",
		"duplicate":                doc + "HTTP: {}\n",
		"alias":                    strings.Replace(doc, `"work/**"`, `&rs "work/**", *rs`, 1),
		"multiple":                 doc + "---\n{}\n",
		"overlap":                  strings.Replace(doc, "registry.cn-hangzhou.aliyuncs.com", "HUB.EXAMPLE.INVALID.:443", 1),
		"invalid glob":             strings.Replace(doc, "work/**", "work/a**", 1),
		"invalid ref":              strings.Replace(doc, "TARGET: acr", "TARGET: nonexistent", 1),
		"invalid endpoint":         strings.Replace(doc, "hub.example.invalid", "user:secret@hub.example.invalid/path", 1),
		"invalid duration":         strings.Replace(doc, "TASK_TIMEOUT: 30m", "TASK_TIMEOUT: 30", 1),
		"invalid reconcile switch": strings.Replace(doc, "  ENABLED: false", "  ENABLED: invalid", 1),
		"missing secret":           strings.Replace(doc, "WEBHOOK_TOKEN_ENV: HUB_TOKEN", "WEBHOOK_TOKEN_ENV: NO_SUCH_REGISTRY_SYNC_TEST_TOKEN_5783", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(invalid); err == nil || strings.Contains(err.Error(), "user:secret") {
				t.Fatalf("invalid config or unsafe error: %v", err)
			}
		})
	}
}

func TestPolicyMatches(t *testing.T) {
	c := &Config{Policies: []Policy{
		{ID: "one", Enabled: true, Source: "zot", Repositories: []string{"team/**/api"}, Include: []string{"v*"}, Exclude: []string{"*-rc*"}, Destinations: []Destination{{"one", "team/", "company/"}, {"two", "team/", "qa/"}}, Notify: []string{"first"}},
		{ID: "two", Enabled: true, Source: "zot", Repositories: []string{"team/*"}, Include: []string{"v?"}, Destinations: []Destination{{"one", "team/", "company/"}}, Notify: []string{"second"}},
	}}
	for _, tc := range []struct {
		repo, tag                 string
		wantTargets, wantChannels int
	}{
		{"team/api", "v1", 2, 2}, {"team/nested/api", "v1", 2, 1}, {"team/api", "v1-rc1", 0, 0}, {"team/no", "latest", 0, 0}, {"team/nested/no", "v1", 0, 0},
	} {
		m, err := Matches(c, "zot", tc.repo, tc.tag)
		if err != nil || len(m) != tc.wantTargets || (len(m) > 0 && len(m[0].Channels) != tc.wantChannels) {
			t.Fatalf("%s:%s -> %v %v", tc.repo, tc.tag, m, err)
		}
	}
	m, err := Matches(c, "zot", "team/api", "v1")
	if err != nil || m[0].Repository != "company/api" || m[1].Repository != "qa/api" || len(m[1].Channels) != 1 || m[1].Channels[0] != "first" {
		t.Fatalf("wrong mapping or channel visibility: %v %v", m, err)
	}
	c.Policies[0].Destinations[0].StripPrefix = "outside/"
	if _, err := Matches(c, "zot", "team/api", "v1"); err == nil {
		t.Fatal("invalid strip mapping accepted")
	}
}

package config

import (
	"errors"
	"strings"
	"testing"
)

func TestSourceProvidersAndEffectiveTokens(t *testing.T) {
	const providers = `{ID: zot, REGISTRY: zot.test, WEBHOOK_TOKEN_ENV: TEST_ZOT, PROVIDERS: [{TYPE: zot}, {TYPE: harbor}]}`
	base := strings.Replace(sourceTypeConfig, `{ID: zot, REGISTRY: zot.test, WEBHOOK_TOKEN_ENV: TEST_ZOT}`, providers, 1)
	legacy, err := loadSourceTypes(t, sourceTypeConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, doc, field string }{
		{"shared default", base, ""},
		{"override", strings.Replace(base, "TYPE: harbor}", "TYPE: harbor, WEBHOOK_TOKEN_ENV: TEST_HARBOR}", 1), ""},
		{"only overrides", strings.Replace(base, providers, `{ID: zot, REGISTRY: zot.test, PROVIDERS: [{TYPE: zot, WEBHOOK_TOKEN_ENV: TEST_ZOT}, {TYPE: harbor, WEBHOOK_TOKEN_ENV: TEST_HARBOR}]}`, 1), ""},
		{"unused default not resolved", strings.Replace(base, providers, `{ID: zot, REGISTRY: zot.test, WEBHOOK_TOKEN_ENV: NOT_SET, PROVIDERS: [{TYPE: zot, WEBHOOK_TOKEN_ENV: TEST_ZOT}]}`, 1), ""},
		{"missing override", strings.Replace(base, "TYPE: harbor}", "TYPE: harbor, WEBHOOK_TOKEN_ENV: NOT_SET}", 1), "SOURCES[0].PROVIDERS[1].WEBHOOK_TOKEN_ENV"},
		{"empty override", strings.Replace(base, "TYPE: harbor}", `TYPE: harbor, WEBHOOK_TOKEN_ENV: ""}`, 1), "SOURCES[0].PROVIDERS[1].WEBHOOK_TOKEN_ENV"},
		{"empty value override", strings.Replace(base, "TYPE: harbor}", "TYPE: harbor, WEBHOOK_TOKEN_ENV: TEST_EMPTY}", 1), "SOURCES[0].PROVIDERS[1].WEBHOOK_TOKEN_ENV"},
		{"no effective token", strings.Replace(base, "WEBHOOK_TOKEN_ENV: TEST_ZOT, ", "", 1), "SOURCES[0].PROVIDERS[0].WEBHOOK_TOKEN_ENV"},
		{"duplicate provider", strings.Replace(base, "TYPE: harbor", "TYPE: zot", 1), "SOURCES[0].PROVIDERS[1].TYPE"},
		{"missing provider type", strings.Replace(base, "TYPE: harbor", "WEBHOOK_TOKEN_ENV: TEST_HARBOR", 1), "SOURCES[0].PROVIDERS[1].TYPE"},
		{"mixed legacy type", strings.Replace(base, "PROVIDERS:", "TYPE: zot, PROVIDERS:", 1), "SOURCES[0].TYPE"},
		{"empty providers", strings.Replace(base, "[{TYPE: zot}, {TYPE: harbor}]", "[]", 1), "SOURCES[0].PROVIDERS"},
		{"harbor event field", strings.Replace(base, "TYPE: harbor}", `TYPE: harbor, EVENT_SOURCE: ""}`, 1), "SOURCES[0].PROVIDERS[1].EVENT_SOURCE"},
		{"bad nested key", strings.Replace(base, "TYPE: harbor}", "TYPE: harbor, EXTRA: 123}", 1), "SOURCES[0].PROVIDERS[1]"},
		{"duplicate source ID", strings.Replace(base, "TARGETS:", "  - {ID: zot, REGISTRY: other.test, WEBHOOK_TOKEN_ENV: TEST_HARBOR}\nTARGETS:", 1), "SOURCES[1].ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEST_EMPTY", "")
			cfg, err := loadSourceTypes(t, tc.doc)
			if tc.field != "" {
				var detail *Error
				if !errors.As(err, &detail) || detail.Field != tc.field || strings.Contains(err.Error(), "hidden-synthetic-secret") || strings.Contains(err.Error(), "fixture-") {
					t.Fatalf("unsafe or wrong diagnostic: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if Revision(cfg) != Revision(legacy) {
				t.Fatal("provider/token change invalidated historical tasks")
			}
			for _, p := range cfg.Sources[0].EventProviders() {
				if p.WebhookTokenEnv == "" {
					t.Fatal("missing effective token reference")
				}
			}
		})
	}
}

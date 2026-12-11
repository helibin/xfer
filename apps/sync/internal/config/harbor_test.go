package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sourceTypeConfig = `CONFIG_VERSION: 1
HTTP: {LISTEN: ':8080', MAX_BODY_BYTES: 2048, METRICS_TOKEN_ENV: TEST_METRICS, ADMIN_TOKEN_ENV: TEST_ADMIN}
STORAGE: {PATH: queue.db}
WORKERS: {SYNC: 1, NOTIFY: 1, TASK_TIMEOUT: 30s, MAX_ATTEMPTS: 1, RETRY_BASE: 1s, RETRY_MAX: 1m}
RECONCILE: {INTERVAL: 1m}
SOURCES:
  - {ID: zot, REGISTRY: zot.test, WEBHOOK_TOKEN_ENV: TEST_ZOT}
TARGETS:
  - {ID: mirror, REGISTRY: mirror.test}
POLICIES:
  - {ID: zot-copy, ENABLED: true, SOURCE: zot, REPOSITORIES: [team/demo], TAGS_INCLUDE: [stable], DESTINATIONS: [{TARGET: mirror}]}
`

func loadSourceTypes(t *testing.T, text string) (*Config, error) {
	t.Helper()
	t.Setenv("TEST_METRICS", "fixture-metrics")
	t.Setenv("TEST_ADMIN", "fixture-admin")
	t.Setenv("TEST_ZOT", "fixture-zot")
	t.Setenv("TEST_HARBOR", "fixture-harbor")
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestSourceTypeAndLegacyRevision(t *testing.T) {
	legacy, err := loadSourceTypes(t, sourceTypeConfig)
	if err != nil {
		t.Fatal(err)
	}
	if got := legacy.Sources[0]; got.Type != SourceZot || got.EventSource != "zotregistry.dev" || got.EventTypePrefix != "zotregistry" {
		t.Fatalf("legacy Zot defaults changed: %+v", got)
	}
	// Captured using the pre-Harbor Revision implementation and the same legacy config.
	const legacyRevision = "782e8540c15180084be3a16e484bbf39096bc215443f43c50613b7bb2c9035c4"
	for _, tc := range []struct {
		name, fields, typ, invalidField string
	}{
		{"implicit zot", "", SourceZot, ""},
		{"explicit zot", ", TYPE: zot", SourceZot, ""},
		{"harbor", ", TYPE: harbor", SourceHarbor, ""},
		{"unknown", ", TYPE: other", "", "TYPE"},
		{"empty", `, TYPE: ""`, "", "TYPE"},
		{"null", ", TYPE: ~", "", "TYPE"},
		{"harbor source", ", TYPE: harbor, EVENT_SOURCE: zotregistry.dev", "", "EVENT_SOURCE"},
		{"harbor empty prefix", `, TYPE: harbor, EVENT_TYPE_PREFIX: ""`, "", "EVENT_TYPE_PREFIX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadSourceTypes(t, strings.Replace(sourceTypeConfig, "TEST_ZOT}", "TEST_ZOT"+tc.fields+"}", 1))
			if tc.invalidField != "" {
				var detail *Error
				if !errors.As(err, &detail) || detail.Field != "SOURCES[0]."+tc.invalidField {
					t.Fatalf("wrong configuration error: %v", err)
				}
				return
			}
			if err != nil || cfg.Sources[0].Type != tc.typ {
				t.Fatalf("source type %s: %v", tc.typ, err)
			}
			if tc.typ == SourceZot && Revision(cfg) != legacyRevision {
				t.Fatalf("legacy revision changed: %s", Revision(cfg))
			}
			if tc.typ == SourceHarbor && (cfg.Sources[0].EventSource != "" || cfg.Sources[0].EventTypePrefix != "") {
				t.Fatal("Harbor inherited Zot event settings")
			}
		})
	}
}

func TestMixedSourceCyclesAndOwnership(t *testing.T) {
	const harbor = `  - {ID: harbor, TYPE: harbor, REGISTRY: harbor.test, WEBHOOK_TOKEN_ENV: TEST_HARBOR}
`
	const policy = `  - {ID: harbor-copy, ENABLED: true, SOURCE: harbor, REPOSITORIES: [team/demo], TAGS_INCLUDE: [stable], DESTINATIONS: [{TARGET: %s}]}
`
	base := strings.Replace(sourceTypeConfig, "TARGETS:\n", harbor+"TARGETS:\n", 1)
	for _, tc := range []struct {
		name, doc, field, reason string
	}{
		{"cycle", strings.NewReplacer("REGISTRY: mirror.test", "REGISTRY: HARBOR.test:443", "POLICIES:\n", "  - {ID: back, REGISTRY: zot.test}\nPOLICIES:\n").Replace(base) + strings.Replace(policy, "%s", "back", 1), "POLICIES", "cycle"},
		{"self loop", strings.Replace(base, "REGISTRY: mirror.test", "REGISTRY: Harbor.test:443", 1) + strings.Replace(policy, "%s", "mirror", 1), "POLICIES", "cycle"},
		{"overlap", base + strings.Replace(policy, "%s", "mirror", 1), "POLICIES[1].DESTINATIONS[0]", "conflicting destination mapping"},
		{"disjoint", base + strings.NewReplacer("%s", "mirror", "[stable]", "[edge]").Replace(policy), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadSourceTypes(t, tc.doc)
			if tc.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var detail *Error
			if !errors.As(err, &detail) || detail.Field != tc.field || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("wrong graph validation error: %v", err)
			}
		})
	}
}

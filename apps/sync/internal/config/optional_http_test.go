package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOptionalHTTPSecrets(t *testing.T) {
	t.Setenv("ONLY_HUB", "fixture-webhook")
	t.Setenv("OPTIONAL_METRICS", "fixture-metrics")
	t.Setenv("OPTIONAL_ADMIN", "fixture-admin")
	t.Setenv("MISSING_OPTIONAL_TOKEN", "")
	base := strings.ReplaceAll(sourceTypeConfig, ", METRICS_TOKEN_ENV: TEST_METRICS, ADMIN_TOKEN_ENV: TEST_ADMIN", "")
	base = strings.ReplaceAll(base, "TEST_ZOT", "ONLY_HUB")
	for _, tc := range []struct {
		name, fields string
		fail         bool
	}{
		{"webhook only", "", false},
		{"metrics only", ", METRICS_TOKEN_ENV: OPTIONAL_METRICS", false},
		{"admin only", ", ADMIN_TOKEN_ENV: OPTIONAL_ADMIN", false},
		{"both enabled", ", METRICS_TOKEN_ENV: OPTIONAL_METRICS, ADMIN_TOKEN_ENV: OPTIONAL_ADMIN", false},
		{"missing metrics", ", METRICS_TOKEN_ENV: MISSING_OPTIONAL_TOKEN", true},
		{"missing admin", ", ADMIN_TOKEN_ENV: MISSING_OPTIONAL_TOKEN", true},
		{"reuse webhook", ", ADMIN_TOKEN_ENV: ONLY_HUB", true},
		{"reuse metrics", ", METRICS_TOKEN_ENV: OPTIONAL_METRICS, ADMIN_TOKEN_ENV: OPTIONAL_METRICS", true},
		{"scoped client without admin", ", API_CLIENTS: [{ID: reader, TOKEN_ENV: OPTIONAL_ADMIN, PERMISSIONS: [tasks:read]}]", false},
		{"scoped client reuse webhook", ", API_CLIENTS: [{ID: reader, TOKEN_ENV: ONLY_HUB, PERMISSIONS: [tasks:read]}]", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(strings.Replace(base, "MAX_BODY_BYTES: 2048}", "MAX_BODY_BYTES: 2048"+tc.fields+"}", 1)), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if (err != nil) != tc.fail {
				t.Fatalf("fail=%v err=%v", tc.fail, err)
			}
		})
	}
}

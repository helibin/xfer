package httpapi

import (
	"net/http/httptest"
	"testing"

	"registry-sync/internal/config"
)

func TestOptionalHTTPRoutesAndScopedClients(t *testing.T) {
	t.Setenv("OPTIONAL_ADMIN", "fixture-admin")
	t.Setenv("OPTIONAL_METRICS", "fixture-metrics")
	t.Setenv("OPTIONAL_READER", "fixture-reader")
	for _, tc := range []struct {
		name, admin, metrics string
		client               bool
	}{
		{"disabled", "", "", false},
		{"metrics only", "", "OPTIONAL_METRICS", false},
		{"admin only", "OPTIONAL_ADMIN", "", false},
		{"both enabled", "OPTIONAL_ADMIN", "OPTIONAL_METRICS", false},
		{"client without admin", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{HTTP: config.HTTP{AdminTokenEnv: tc.admin, MetricsTokenEnv: tc.metrics}}
			if tc.client {
				cfg.HTTP.APIClients = []config.APIClient{{ID: "reader", TokenEnv: "OPTIONAL_READER", Permissions: []string{config.TasksRead}}}
			}
			handler := New(cfg, &fakeBackend{}, nil)
			request := func(method, path, token string, want int) {
				t.Helper()
				r := httptest.NewRequest(method, path, nil)
				if token != "" {
					r.Header.Set("Authorization", "Bearer "+token)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s %s: %d %s want %d", method, path, w.Code, w.Body, want)
				}
			}
			for _, token := range []string{"", "wrong", "fixture-admin", "fixture-reader"} {
				metrics := 404
				if tc.metrics != "" {
					metrics = 401
				}
				request("GET", "/metrics", token, metrics)
				batches := 404
				if tc.admin != "" || tc.client {
					batches = 401
				}
				if tc.admin != "" && token == "fixture-admin" || tc.client && token == "fixture-reader" {
					batches = 200
				}
				request("GET", "/v1/batches", token, batches)
			}
			if tc.metrics != "" {
				request("GET", "/metrics", "fixture-metrics", 200)
			}
			if tc.client {
				request("POST", "/v1/batches/7/retry", "fixture-reader", 403)
				request("POST", "/v1/batches/7/retry", "fixture-admin", 401)
			}
			request("GET", "/health/live", "", 200)
		})
	}
}

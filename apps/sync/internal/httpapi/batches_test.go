package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

func TestBatchAPI(t *testing.T) {
	for key, value := range map[string]string{
		"READ_TOKEN": "fixture-list", "RETRY_TOKEN": "fixture-retry", "ADMIN_TOKEN": "fixture-admin", "SOURCE_TOKEN": "fixture-source", "METRICS_TOKEN": "fixture-metrics",
	} {
		t.Setenv(key, value)
	}
	cfg := &config.Config{
		HTTP: config.HTTP{AdminTokenEnv: "ADMIN_TOKEN", MetricsTokenEnv: "METRICS_TOKEN", APIClients: []config.APIClient{
			{ID: "reader", TokenEnv: "READ_TOKEN", Permissions: []string{config.TasksRead}},
			{ID: "operator", TokenEnv: "RETRY_TOKEN", Permissions: []string{config.TasksRetry}},
		}},
		Sources: []config.Source{{Registry: config.Registry{ID: "primary"}, WebhookTokenEnv: "SOURCE_TOKEN"}},
	}
	var logs bytes.Buffer
	var retryErr error
	retryCalls := 0
	backend := &fakeBackend{retry: func(ctx context.Context, id int64) (model.RetryResult, error) {
		t.Helper()
		retryCalls++
		deadline, ok := ctx.Deadline()
		if remaining := time.Until(deadline); id != 7 || !ok || remaining <= 0 || remaining > 25*time.Second {
			t.Fatalf("retry id=%d deadline remaining=%v", id, remaining)
		}
		return model.RetryResult{
			Batch:   model.Batch{ID: 8, RetryOf: &id, Source: "private-source", Repository: "private/repo", Digest: "private-digest", Tasks: []model.Task{{ID: 9}}},
			Created: retryCalls == 1,
		}, retryErr
	}}
	handler := New(cfg, backend, slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Setenv("READ_TOKEN", "fixture-rotated")
	requestIDs := map[string]bool{}
	request := func(method, uri, token, body string, code int, status string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, uri, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		r.Header.Set("X-Request-ID", "untrusted-request-id")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code || (status != "" && w.Body.String() != fmt.Sprintf("{\"status\":%q}\n", status)) {
			t.Fatalf("%s %s: got %d %s, want %d %s", method, uri, w.Code, w.Body, code, status)
		}
		if strings.HasPrefix(uri, "/v1/batches") {
			rid := w.Header().Get("X-Request-ID")
			if rid == "" || rid == "untrusted-request-id" || requestIDs[rid] || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("invalid batch API response headers: %v", w.Header())
			}
			requestIDs[rid] = true
			if (w.Header().Get("WWW-Authenticate") == "Bearer") != (code == 401) {
				t.Fatalf("invalid batch API authentication headers: %v", w.Header())
			}
		}
		return w
	}
	for _, token := range []string{"", "fixture-rotated", "fixture-metrics", "fixture-source"} {
		request("GET", "/v1/batches?invalid=untrusted-query", token, "", 401, "unauthorized")
	}
	request("GET", "/v1/batches/invalid", "fixture-retry", "", 403, "forbidden")
	request("POST", "/v1/batches/7/retry", "fixture-list", "untrusted-body", 403, "forbidden")
	request("GET", "/metrics", "fixture-list", "", 401, "unauthorized")
	request("POST", "/v1/events/zot/primary", "fixture-retry", "", 401, "unauthorized")
	for _, query := range []string{
		"limit=0", "limit=101", "limit=1&limit=2", "before_id=-1", "before_id=9223372036854775808", "unknown=x", "tag=", "tag=%", "tag=bad%2Ftag", "source=+invalid", "target=.", "repository=%2Ffoo", "state=bogus", "limit=1&",
	} {
		request("GET", "/v1/batches?"+query, "fixture-list", "", 400, "invalid_query")
	}
	request("GET", "/v1/batches/7?ignored=1", "fixture-list", "", 400, "invalid_query")
	request("GET", "/v1/batches/0", "fixture-list", "", 400, "invalid_batch_id")
	request("POST", "/v1/batches/7/retry?tag=v1", "fixture-retry", "", 400, "invalid_request")
	request("POST", "/v1/batches/7/retry?", "fixture-retry", "", 400, "invalid_request")
	request("POST", "/v1/batches/7/retry", "fixture-retry", "untrusted-body", 400, "invalid_request")
	for _, encoding := range [][]string{{"chunked"}, nil} {
		r := httptest.NewRequest("POST", "/v1/batches/7/retry", strings.NewReader("untrusted-body"))
		r.Header.Set("Authorization", "Bearer fixture-retry")
		r.ContentLength, r.TransferEncoding = 0, encoding
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_request") {
			t.Fatalf("streaming retry body accepted: %d %s", w.Code, w.Body)
		}
	}
	if len(backend.filters)+backend.batchCalls+retryCalls != 0 {
		t.Fatal("unauthenticated, forbidden, or invalid requests reached storage")
	}
	w := request("GET", "/v1/batches", "fixture-list", "", 200, "")
	if w.Body.String() != "{\"items\":[]}\n" || backend.filters[0] != (model.BatchFilter{Limit: 20}) {
		t.Fatalf("unexpected default list: %s (%+v)", w.Body, backend.filters[0])
	}
	backend.page = model.BatchPage{Items: []model.Batch{{ID: 7}}, NextBeforeID: 7}
	w = request("GET", "/v1/batches?limit=100&before_id=8&source=primary&target=mirror&repository=team%2Fapi&tag=v1&state=canceled", "fixture-admin", "", 200, "")
	want := model.BatchFilter{Limit: 100, BeforeID: 8, Source: "primary", Target: "mirror", Repository: "team/api", Tag: "v1", State: "canceled"}
	if backend.filters[1] != want || !strings.Contains(w.Body.String(), `"next_before_id":7`) || !strings.Contains(w.Body.String(), `"tasks":[]`) {
		t.Fatalf("incorrect list: %s (%+v)", w.Body, backend.filters[1])
	}
	request("GET", "/v1/batches?state=running", "fixture-list", "", 200, "")
	if backend.filters[2] != (model.BatchFilter{Limit: 20, State: "running"}) {
		t.Fatalf("incorrect running filter: %+v", backend.filters[2])
	}
	request("GET", "/v1/batches/7", "fixture-list", "", 200, "")
	request("GET", "/v1/batches/7", "fixture-admin", "", 200, "")
	for _, tc := range []struct {
		token   string
		code    int
		created bool
	}{
		{"fixture-retry", 202, true}, {"fixture-admin", 200, false},
	} {
		w := request("POST", "/v1/batches/7/retry", tc.token, "", tc.code, "")
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result) != 2 || result["batch_id"] != float64(8) || result["created"] != tc.created {
			t.Fatalf("incorrect retry receipt or batch metadata disclosed: %s (%v)", w.Body, err)
		}
	}
	for _, tc := range []struct {
		err    error
		code   int
		status string
	}{
		{model.ErrNotFound, 404, "not_found"}, {model.ErrBatchNotRetryable, 409, "batch_not_retryable"},
		{model.ErrSourceChanged, 409, "source_changed"}, {model.ErrPolicyChanged, 409, "policy_changed"},
		{model.ErrRetryTooSoon, 429, "retry_too_soon"}, {model.ErrSourceUnavailable, 503, "source_unavailable"},
		{errors.New("untrusted-backend-error"), 503, "storage_unavailable"},
	} {
		retryErr = fmt.Errorf("untrusted-backend-error: %w", tc.err)
		w := request("POST", "/v1/batches/7/retry", "fixture-retry", "", tc.code, tc.status)
		if (w.Header().Get("Retry-After") == "5") != (tc.code == 429) {
			t.Fatalf("incorrect retry cooldown headers: %v", w.Header())
		}
	}
	for _, key := range []string{"fixture-", "untrusted-"} {
		if strings.Contains(logs.String(), key) {
			t.Fatalf("audit log exposed raw input: %s", logs.String())
		}
	}
	var accepted bool
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] != "api_request" {
			continue
		}
		if entry["status"] == "unauthorized" && entry["client_id"] != nil {
			t.Fatalf("unauthenticated audit entry claimed an identity: %s", line)
		}
		if entry["status"] == "accepted" {
			rid, _ := entry["request_id"].(string)
			if !requestIDs[rid] || entry["action"] != "retry_batch" || entry["client_id"] != "operator" || entry["batch_id"] != float64(7) || entry["new_batch_id"] != float64(8) || entry["http_status"] != float64(202) {
				t.Fatalf("incomplete retry audit entry: %s", line)
			}
			accepted = true
		}
	}
	if !accepted {
		t.Fatal("retry audit entry missing")
	}
}

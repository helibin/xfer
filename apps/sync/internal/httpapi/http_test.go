package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

type fakeBackend struct {
	events     map[string]model.Event
	fail       error
	batchCalls int
	filters    []model.BatchFilter
	page       model.BatchPage
	retry      func(context.Context, int64) (model.RetryResult, error)
}

func (f *fakeBackend) Submit(_ context.Context, e model.Event) (bool, error) {
	if f.fail != nil {
		return false, f.fail
	}
	if old, ok := f.events[e.ID]; ok {
		if old.Hash != e.Hash {
			return false, model.ErrConflict
		}
		return true, nil
	}
	f.events[e.ID] = e
	return false, nil
}
func (f *fakeBackend) Batch(_ context.Context, id int64) (model.Batch, error) {
	f.batchCalls++
	if id != 7 {
		return model.Batch{}, model.ErrNotFound
	}
	return model.Batch{ID: id}, nil
}
func (f *fakeBackend) Batches(_ context.Context, filter model.BatchFilter) (model.BatchPage, error) {
	f.filters = append(f.filters, filter)
	return f.page, f.fail
}
func (f *fakeBackend) RetryBatch(ctx context.Context, id int64) (model.RetryResult, error) {
	return f.retry(ctx, id)
}
func (f *fakeBackend) Ready(context.Context) error { return f.fail }

func TestWebhookAndProtectedRoutes(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/fixtures/zot-v2.1.23-binary.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Headers map[string]string
		Body    json.RawMessage
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FIXTURE_ZOT_TOKEN", "source-only")
	t.Setenv("FIXTURE_ADMIN_TOKEN", "admin-only")
	t.Setenv("FIXTURE_METRICS_TOKEN", "metrics-only")
	config := &config.Config{HTTP: config.HTTP{MaxBodyBytes: 1024, AdminTokenEnv: "FIXTURE_ADMIN_TOKEN", MetricsTokenEnv: "FIXTURE_METRICS_TOKEN"}, Sources: []config.Source{{Registry: config.Registry{ID: "zot"}, WebhookTokenEnv: "FIXTURE_ZOT_TOKEN", EventSource: fixture.Headers["Ce-Source"], EventTypePrefix: "zotregistry"}}}
	backend := &fakeBackend{events: map[string]model.Event{}}
	var logs bytes.Buffer
	api := New(config, backend, slog.New(slog.NewJSONHandler(&logs, nil)))
	binary := func(body []byte) *http.Request {
		req := httptest.NewRequest("POST", "/v1/events/zot/zot", bytes.NewReader(body))
		for k, v := range fixture.Headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Authorization", "Bearer source-only")
		return req
	}
	assert := func(req *http.Request, code int, contains string) {
		t.Helper()
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != code || !strings.Contains(w.Body.String(), contains) || strings.Contains(w.Body.String(), "private-stub-data") {
			t.Fatalf("%s %s: got %d %s, want %d %s", req.Method, req.URL.Path, w.Code, w.Body.String(), code, contains)
		}
	}
	request := binary(fixture.Body)
	request.Header.Add("Ce-Id", "also-present")
	assert(request, 400, "invalid_event")
	request = binary(fixture.Body)
	request.Header.Add("Authorization", "Bearer source-only")
	assert(request, 401, "unauthorized")
	request = binary(fixture.Body)
	request.Header.Set("Ce-Source", "https://wrong.example")
	assert(request, 401, "unauthorized")
	request = binary(fixture.Body)
	request.Header.Set("Ce-Type", "zotregistry.image.deleted")
	assert(request, 200, "ignored")
	request = binary(bytes.Repeat([]byte("x"), 1025))
	request.ContentLength = -1
	assert(request, 413, "body_too_large")
	if len(backend.events) != 0 {
		t.Fatal("invalid or ignored event was submitted")
	}
	backend.fail = errors.New("private-stub-data")
	assert(binary(fixture.Body), 503, "storage_unavailable")
	assert(httptest.NewRequest("GET", "/health/ready", nil), 503, "not_ready")
	backend.fail = nil
	assert(binary(fixture.Body), 202, "accepted")
	assert(binary(fixture.Body), 200, "duplicate")
	structured := fmt.Sprintf(`{"specversion":"1.0","id":%q,"source":%q,"type":%q,"data":%s}`, fixture.Headers["Ce-Id"], fixture.Headers["Ce-Source"], fixture.Headers["Ce-Type"], fixture.Body)
	request = httptest.NewRequest("POST", "/v1/events/zot/zot", strings.NewReader(structured))
	request.Header.Set("Content-Type", structuredJSON)
	request.Header.Set("Authorization", "Bearer source-only")
	assert(request, 200, "duplicate")
	request = httptest.NewRequest("POST", "/v1/events/zot/zot", strings.NewReader(structured))
	request.Header.Set("Content-Type", structuredJSON)
	request.Header.Set("Authorization", "Bearer source-only")
	request.Header.Set("Ce-Source", `"`+fixture.Headers["Ce-Source"]+`"`)
	assert(request, 200, "duplicate")
	request = httptest.NewRequest("POST", "/v1/events/zot/zot", strings.NewReader(structured))
	request.Header.Set("Content-Type", structuredJSON)
	request.Header.Set("Authorization", "Bearer source-only")
	request.Header.Set("Ce-Source", "https://wrong.example")
	assert(request, 400, "invalid_event")
	edited := map[string]any{}
	if err := json.Unmarshal(fixture.Body, &edited); err != nil {
		t.Fatal(err)
	}
	edited["reference"] = "other"
	newBody, _ := json.Marshal(edited)
	assert(binary(newBody), 409, "event_conflict")
	edited["reference"] = edited["digest"]
	newBody, _ = json.Marshal(edited)
	request = binary(newBody)
	request.Header.Set("Ce-Id", "digest-reference")
	assert(request, 202, "accepted")
	if got := backend.events["digest-reference"]; got.Reference != got.Digest {
		t.Fatalf("reference wasn't preserved: %v", got)
	}
	edited["manifest"] = map[string]any{}
	newBody, _ = json.Marshal(edited)
	assert(binary(newBody), 400, "invalid_event")
	assert(binary([]byte(`{"name":"one","name":"two"}`)), 400, "invalid_event")
	assert(httptest.NewRequest("GET", "/health/live", nil), 200, "live")
	assert(httptest.NewRequest("GET", "/health/ready", nil), 200, "ready")
	request = httptest.NewRequest("GET", "/v1/batches/7", nil)
	request.Header.Set("Authorization", "Bearer metrics-only")
	assert(request, 401, "unauthorized")
	request = httptest.NewRequest("GET", "/v1/batches/7", nil)
	request.Header.Set("Authorization", "Bearer admin-only")
	assert(request, 200, `"tasks":[]`)
	request = httptest.NewRequest("GET", "/v1/batches/8", nil)
	request.Header.Set("Authorization", "Bearer admin-only")
	assert(request, 404, "not_found")
	request = httptest.NewRequest("GET", "/metrics", nil)
	request.Header.Set("Authorization", "Bearer metrics-only")
	assert(request, 200, "registry_sync_webhook_events_total")
	for _, secret := range []string{"source-only", "admin-only", "metrics-only", "private-stub-data", string(fixture.Body)} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("webhook log leaked secret or request body: %s", logs.String())
		}
	}
	outcomes := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid log: %s (%v)", line, err)
		}
		if entry["msg"] == "api_request" {
			continue
		}
		if entry["msg"] != "webhook_received" || entry["source"] != "zot" {
			t.Fatalf("invalid webhook log: %s", line)
		}
		status, _ := entry["status"].(string)
		outcomes[status] = true
		if status == "unauthorized" && entry["reason"] != "invalid_webhook_token" && entry["reason"] != "event_source_mismatch" {
			t.Fatalf("missing rejection reason: %s", line)
		}
		if status == "accepted" && (entry["repository"] == nil || entry["reference"] == nil || entry["http_status"] != float64(202)) {
			t.Fatalf("missing accepted event context: %s", line)
		}
	}
	for _, status := range []string{"accepted", "duplicate", "ignored", "unauthorized", "invalid_event", "body_too_large", "storage_unavailable", "event_conflict"} {
		if !outcomes[status] {
			t.Errorf("missing webhook outcome log %s", status)
		}
	}
}

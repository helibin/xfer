package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

type harborFixture struct {
	Headers map[string]string
	Body    json.RawMessage
}

func readHarborFixture(t *testing.T, name string) harborFixture {
	t.Helper()
	data, err := os.ReadFile("../../contracts/fixtures/harbor-" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture harborFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func (f harborFixture) request(path string, auth ...string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(f.Body))
	for key, value := range f.Headers {
		r.Header.Set(key, value)
	}
	for _, value := range auth {
		r.Header.Add("Authorization", value)
	}
	return r
}

func TestDecodeHarborFixtures(t *testing.T) {
	for _, tc := range []struct {
		name, typ, source string
		digestOnly, multi bool
	}{
		{"v2.14.0-default-tag", model.HarborDefaultPush, "harbor", false, false},
		{"v2.14.0-default-digest", model.HarborDefaultPush, "harbor", true, false},
		{"v2.14.0-cloudevents-tag", model.HarborCloudPush, "/projects/1/webhook/policies/2", false, false},
		{"v2.14.0-cloudevents-digest", model.HarborCloudPush, "/projects/1/webhook/policies/2", true, false},
		{"v2.14-multi-resource-synthetic", model.HarborCloudPush, "/projects/1/webhook/policies/2", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := readHarborFixture(t, tc.name)
			decode := func(body []byte) []model.Event {
				t.Helper()
				incoming, ignored, err := decodeHarbor(fixture.request("/"), body, "harbor-fixture")
				if err != nil || ignored || len(incoming) == 0 {
					t.Fatalf("failed to decode push: ignored=%v, err=%v", ignored, err)
				}
				return incoming
			}
			incoming := decode(fixture.Body)
			wantLen := 1
			if tc.multi {
				wantLen = 2
			}
			if len(incoming) != wantLen {
				t.Fatalf("got %d events, want %d", len(incoming), wantLen)
			}
			changedURL := bytes.ReplaceAll(fixture.Body, []byte("localhost:19884"), []byte("untrusted.invalid:1234"))
			replayed := decode(changedURL)
			var envelope struct{ ID string }
			if err := json.Unmarshal(fixture.Body, &envelope); err != nil {
				t.Fatal(err)
			}
			for i, event := range incoming {
				if event != replayed[i] || event.ID == "" || event.Hash == "" || event.Type != tc.typ || event.Source != tc.source || event.SourceID != "harbor-fixture" || event.Repository != "library/webhook-probe" {
					t.Fatalf("unexpected normalized event: %+v", event)
				}
				if tc.typ == model.HarborCloudPush && ((!tc.multi && event.ID != envelope.ID) || (tc.multi && !strings.HasPrefix(event.ID, envelope.ID+":"))) {
					t.Fatalf("unexpected CloudEvents ID: %s", event.ID)
				}
				wantReference := "tagged"
				if tc.digestOnly || i == 1 {
					wantReference = event.Digest
				}
				if event.Reference != wantReference || !digestPattern.MatchString(event.Digest) {
					t.Fatalf("wrong reference or digest in %+v", event)
				}
			}
			if tc.multi && incoming[0].ID == incoming[1].ID {
				t.Fatal("resource IDs collided")
			}
			if tc.digestOnly {
				tag := []byte(`"tag": "` + incoming[0].Digest + `"`)
				for _, alternative := range [][]byte{
					bytes.Replace(fixture.Body, append(tag, ','), nil, 1),
					bytes.Replace(fixture.Body, tag, []byte(`"tag": ""`), 1),
				} {
					if got := decode(alternative)[0]; got != incoming[0] {
						t.Fatalf("untagged representations should deduplicate: %+v", got)
					}
				}
			}
		})
	}
}

func TestHarborWebhookValidationAndAuthentication(t *testing.T) {
	t.Setenv("HARBOR_TEST_TOKEN", "harbor-fixture-token")
	t.Setenv("ZOT_TEST_TOKEN", "zot-fixture-token")
	cfg := &config.Config{HTTP: config.HTTP{MaxBodyBytes: 2048}, Sources: []config.Source{
		{Registry: config.Registry{ID: "harbor"}, Type: config.SourceHarbor, WebhookTokenEnv: "HARBOR_TEST_TOKEN"},
		{Registry: config.Registry{ID: "zot"}, WebhookTokenEnv: "ZOT_TEST_TOKEN"},
	}}
	backend := &fakeBackend{events: map[string]model.Event{}}
	var logs bytes.Buffer
	api := New(cfg, backend, slog.New(slog.NewJSONHandler(&logs, nil)))
	fixture := readHarborFixture(t, "v2.14.0-cloudevents-tag")
	valid := string(fixture.Body)
	const path = "/v1/events/harbor/harbor"
	const auth = "harbor-fixture-token"
	assert := func(r *http.Request, code int, status string) {
		t.Helper()
		start := logs.Len()
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != code || !strings.Contains(w.Body.String(), `"status":"`+status+`"`) {
			t.Fatalf("got %d %s, want %d %s", w.Code, w.Body.String(), code, status)
		}
		if status == "ignored" || status == "accepted" {
			var entry map[string]any
			if err := json.Unmarshal(logs.Bytes()[start:], &entry); err != nil {
				t.Fatal(err)
			}
			if status == "ignored" {
				_, hasRepository := entry["repository"]
				_, hasReference := entry["reference"]
				if hasRepository || hasReference {
					t.Fatalf("unexpected repository or reference in ignored event log: %v", entry)
				}
			} else if entry["repository"] != "library/webhook-probe" || entry["reference"] != "tagged" {
				t.Fatalf("missing repository or reference in accepted event log: %v", entry)
			}
		}
	}
	for _, credentials := range [][]string{nil, {"Bare " + auth}, {"zot-fixture-token"}, {auth, auth}, {auth + "," + auth}} {
		assert(fixture.request(path, credentials...), 401, "unauthorized")
	}
	assert(fixture.request("/v1/events/harbor/zot", "zot-fixture-token"), 404, "unknown_source")
	assert(fixture.request("/v1/events/zot/harbor", "Bearer "+auth), 404, "unknown_source")
	assert(fixture.request("/v1/events/zot/zot", "zot-fixture-token"), 401, "unauthorized")
	for _, body := range []string{
		`{"type":"harbor.artifact.pushed","type":"harbor.artifact.pulled"}`,
		strings.Replace(valid, `"specversion": "1.0"`, `"specversion": "0.3"`, 1),
		strings.Replace(valid, `"source": "/projects/1/webhook/policies/2"`, `"source": "bad source"`, 1),
		strings.Replace(valid, `"id":`, `"other_id":`, 1),
		strings.Replace(valid, `"data":`, `"data_base64":`, 1),
		strings.Replace(valid, `"name": "webhook-probe"`, `"name": "mismatch"`, 1),
		strings.Replace(valid, `"resources": [`, `"resources": [], "unexpected": [`, 1),
		strings.Replace(valid, `"tag": "tagged"`, `"tag": "bad/tag"`, 1),
		strings.Replace(valid, `"tag": "tagged"`, `"tag": "sha256:`+strings.Repeat("0", 64)+`"`, 1),
		strings.Replace(valid, `"tag": "tagged"`, `"tag": null`, 1),
		strings.Replace(valid, `"digest": "sha256:`, `"digest": "sha512:`, 1),
	} {
		bad := fixture
		bad.Body = json.RawMessage(body)
		assert(bad.request(path, auth), 400, "invalid_event")
	}
	badContentType := fixture.request(path, auth)
	badContentType.Header.Set("Content-Type", "application/xml")
	assert(badContentType, 400, "invalid_event")
	assert(harborFixture{fixture.Headers, bytes.Repeat([]byte("x"), 2049)}.request(path, auth), 413, "body_too_large")
	fixture.Body = json.RawMessage(strings.Replace(valid, model.HarborCloudPush, "harbor.artifact.pulled", 1))
	assert(fixture.request(path, auth), 200, "ignored")
	defaultOther := harborFixture{map[string]string{"Content-Type": "application/json"}, json.RawMessage(`{"type":"PULL_ARTIFACT","occur_at":1}`)}
	assert(defaultOther.request(path, auth), 200, "ignored")
	if len(backend.events) != 0 {
		t.Fatal("invalid or ignored request reached storage")
	}
	fixture.Body = json.RawMessage(valid)
	assert(fixture.request(path, auth), 202, "accepted")
	assert(fixture.request(path, "Bearer "+auth), 200, "duplicate")
	fixture.Body = json.RawMessage(strings.Replace(valid, `"tag": "tagged"`, `"tag": "changed"`, 1))
	assert(fixture.request(path, auth), 409, "event_conflict")
	if strings.Contains(logs.String(), auth) || strings.Contains(logs.String(), "zot-fixture-token") {
		t.Fatal("webhook credentials leaked into logs")
	}
}

type harborBatchBackend struct {
	fakeBackend
	results []error
	calls   int
}

func (b *harborBatchBackend) Submit(ctx context.Context, event model.Event) (bool, error) {
	index := b.calls
	b.calls++
	if index < len(b.results) && b.results[index] != nil {
		return false, b.results[index]
	}
	return b.fakeBackend.Submit(ctx, event)
}

func TestHarborMultiResourceAggregate(t *testing.T) {
	t.Setenv("HARBOR_TEST_TOKEN", "harbor-fixture-token")
	cfg := &config.Config{HTTP: config.HTTP{MaxBodyBytes: 2048}, Sources: []config.Source{
		{Registry: config.Registry{ID: "harbor"}, Type: config.SourceHarbor, WebhookTokenEnv: "HARBOR_TEST_TOKEN"},
	}}
	fixture := readHarborFixture(t, "v2.14-multi-resource-synthetic")
	backend := &harborBatchBackend{fakeBackend: fakeBackend{events: map[string]model.Event{}}, results: []error{nil, errors.New("fixture storage failure")}}
	api := New(cfg, backend, nil)
	check := func(code int, status string) {
		t.Helper()
		backend.calls = 0
		w := httptest.NewRecorder()
		api.ServeHTTP(w, fixture.request("/v1/events/harbor/harbor", "harbor-fixture-token"))
		if w.Code != code || backend.calls != 2 || !strings.Contains(w.Body.String(), status) {
			t.Fatalf("got %d %s after %d submits, want %d %s after 2", w.Code, w.Body.String(), backend.calls, code, status)
		}
	}
	check(503, "storage_unavailable")
	backend.results = nil
	check(202, "accepted")
	check(200, "duplicate")
	backend.results = []error{model.ErrConflict, errors.New("fixture storage failure")}
	check(409, "event_conflict")
}

func TestHarborDefaultWebhookReplayAfterStorageFailure(t *testing.T) {
	t.Setenv("HARBOR_TEST_TOKEN", "harbor-fixture-token")
	cfg := &config.Config{HTTP: config.HTTP{MaxBodyBytes: 2048}, Sources: []config.Source{
		{Registry: config.Registry{ID: "harbor"}, Type: config.SourceHarbor, WebhookTokenEnv: "HARBOR_TEST_TOKEN"},
	}}
	fixture := readHarborFixture(t, "v2.14.0-default-tag")
	fixture.Headers["Content-Type"] = "application/json; charset=utf-8"
	fixture.Body = json.RawMessage(strings.NewReplacer(
		`"name": "webhook-probe"`, `"name": "a/b"`,
		`"namespace": "library"`, `"namespace": "ns"`,
		"library/webhook-probe", "ns/a/b",
	).Replace(string(fixture.Body)))
	backend := &harborBatchBackend{
		fakeBackend: fakeBackend{events: map[string]model.Event{}},
		results:     []error{errors.New("fixture storage failure")},
	}
	api := New(cfg, backend, nil)
	for i, want := range []struct {
		code, stored int
		status       string
	}{
		{503, 0, "storage_unavailable"},
		{202, 1, "accepted"},
		{200, 1, "duplicate"},
	} {
		w := httptest.NewRecorder()
		api.ServeHTTP(w, fixture.request("/v1/events/harbor/harbor", "harbor-fixture-token"))
		if w.Code != want.code || !strings.Contains(w.Body.String(), `"status":"`+want.status+`"`) {
			t.Fatalf("delivery %d: got %d %s, want %d %s", i+1, w.Code, w.Body.String(), want.code, want.status)
		}
		if backend.calls != i+1 || len(backend.events) != want.stored {
			t.Fatalf("delivery %d: got %d submits and %d stored events, want %d and %d", i+1, backend.calls, len(backend.events), i+1, want.stored)
		}
	}
	for _, event := range backend.events {
		if event.ID == "" || event.Type != model.HarborDefaultPush || event.Repository != "ns/a/b" || event.Reference != "tagged" {
			t.Fatalf("unexpected queued event: %+v", event)
		}
	}
}

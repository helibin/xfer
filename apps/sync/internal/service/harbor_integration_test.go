package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"registry-sync/internal/config"
	"registry-sync/internal/httpapi"
	"registry-sync/internal/model"
)

func TestMixedZotHarborWebhookPipeline(t *testing.T) {
	zot, zotRegistry := fakeRegistry(t)
	harbor, _ := fakeRegistry(t)
	harborEndpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = strings.Replace(r.URL.Path, "/v2/team/demo/", "/v2/demo/", 1)
		harbor.serve(w, r)
	}))
	t.Cleanup(harborEndpoint.Close)
	target, targetRegistry := fakeRegistry(t)
	cfg := testConfig(t, zotRegistry, targetRegistry)
	cfg.HTTP.MaxBodyBytes = 2048
	cfg.Reconcile.Enabled = false
	cfg.Sources[0].EventSource = "zotregistry.dev"
	cfg.Sources[0].WebhookTokenEnv = "TEST_ZOT_WEBHOOK"
	cfg.Sources = append(cfg.Sources, config.Source{
		Registry: config.Registry{ID: "harbor", Host: strings.TrimPrefix(harborEndpoint.URL, "http://"), PlainHTTP: true},
		Type:     config.SourceHarbor, WebhookTokenEnv: "TEST_HARBOR_WEBHOOK",
	})
	cfg.Policies = append(cfg.Policies, config.Policy{ID: "harbor-copy", Source: "harbor", Enabled: true,
		Repositories: []string{"team/demo"}, Include: []string{"edge", "candidate"},
		Destinations: []config.Destination{{Target: "target", StripPrefix: "team/"}},
	})
	t.Setenv("TEST_ZOT_WEBHOOK", "fixture-zot")
	t.Setenv("TEST_HARBOR_WEBHOOK", "fixture-harbor")
	zotDigest, _ := zot.image("zot", nil)
	zot.tag("stable", zotDigest)
	harborDigest, _ := harbor.image("harbor", nil)
	harbor.tag("edge", harborDigest)
	harbor.tag("candidate", harborDigest)
	svc := openTest(t, cfg, nil)
	api := httpapi.New(cfg, svc, nil)

	const harborData = `{"repository":{"name":"demo","namespace":"team","repo_full_name":"team/demo"},"resources":[{"tag":%q,"digest":%q,"resource_url":"invalid.example/ignored"}]}`
	zotBody := fmt.Sprintf(`{"name":"demo","reference":"stable","digest":%q,"mediaType":"application/vnd.oci.image.index.v1+json"}`, zotDigest)
	defaultEvent := func(tag string) string {
		return fmt.Sprintf(`{"type":"PUSH_ARTIFACT","occur_at":12,"event_data":%s}`, fmt.Sprintf(harborData, tag, harborDigest))
	}
	cloudBody := fmt.Sprintf(`{"specversion":"1.0","type":"harbor.artifact.pushed","source":"/projects/1/webhook/policies/2","id":"fixture-cloud","data":%s}`, fmt.Sprintf(harborData, "candidate", harborDigest))
	for _, item := range []struct{ source, body, media string }{
		{"zot", zotBody, "application/json"},
		{"harbor", defaultEvent("edge"), "application/json"},
		{"harbor", cloudBody, "application/cloudevents+json"},
		{"harbor", defaultEvent(harborDigest), "application/json"},
	} {
		for _, expected := range []int{202, 200} {
			path := "/v1/events/harbor/harbor"
			if item.source == "zot" {
				path = "/v1/events/zot/source"
			}
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(item.body))
			req.Header.Set("Content-Type", item.media)
			req.Header.Set("Authorization", "Bearer fixture-"+item.source)
			if item.source == "zot" {
				req.Header.Set("Ce-Specversion", "1.0")
				req.Header.Set("Ce-Source", "zotregistry.dev")
				req.Header.Set("Ce-Type", "zotregistry.image.updated")
				req.Header.Set("Ce-Id", "fixture-zot-id")
			}
			response := httptest.NewRecorder()
			api.ServeHTTP(response, req)
			if response.Code != expected {
				t.Fatalf("%s got %d %s, want %d", item.source, response.Code, response.Body.String(), expected)
			}
		}
	}
	for range 4 {
		runStep(t, svc.eventStep)
	}
	var processed, ignored int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE state='processed'), COUNT(*) FILTER (WHERE state='ignored' AND reference=digest) FROM events`).Scan(&processed, &ignored); err != nil || processed != 3 || ignored != 1 {
		t.Fatalf("processed=%d ignored digest=%d err=%v", processed, ignored, err)
	}
	for range 3 {
		runStep(t, svc.taskStep)
	}
	batches, err := svc.Batches(t.Context(), model.BatchFilter{Limit: 10})
	if err != nil || len(batches.Items) != 3 {
		t.Fatalf("batches=%+v err=%v", batches, err)
	}
	for _, batch := range batches.Items {
		if batch.State != "succeeded" || len(batch.Tasks) != 1 || batch.Tasks[0].Target != "target" || batch.Tasks[0].Repository != "demo" {
			t.Fatalf("unexpected batch: %+v", batch)
		}
	}
	target.mu.Lock()
	defer target.mu.Unlock()
	if len(target.tags) != 3 || target.tags["stable"] != zotDigest || target.tags["edge"] != harborDigest || target.tags["candidate"] != harborDigest {
		t.Fatalf("unexpected tags at the target: %+v", target.tags)
	}
}

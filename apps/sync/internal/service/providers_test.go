package service

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"registry-sync/internal/config"
	"registry-sync/internal/httpapi"
)

func TestLogicalSourceProvidersPipeline(t *testing.T) {
	for _, mode := range []string{"shared", "one override", "independent"} {
		t.Run(mode, func(t *testing.T) {
			source, _ := fakeRegistry(t)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.URL.Path = strings.ReplaceAll(strings.ReplaceAll(r.URL.Path, "/work/demo/", "/demo/"), "/public/demo/", "/demo/")
				source.serve(w, r)
			}))
			t.Cleanup(endpoint.Close)
			target, dst := fakeRegistry(t)
			cfg := testConfig(t, config.Registry{Host: strings.TrimPrefix(endpoint.URL, "http://"), PlainHTTP: true}, dst)
			cfg.Reconcile.Enabled = false
			cfg.HTTP.MaxBodyBytes = 4096
			cfg.Sources[0].WebhookTokenEnv = "TEST_SHARED"
			cfg.Sources[0].Providers = []config.Provider{{Type: "zot", EventSource: "https://hub.example.invalid", EventTypePrefix: "zotregistry"}, {Type: "harbor"}}
			for _, name := range []string{"TEST_SHARED", "TEST_ZOT", "TEST_HARBOR"} {
				t.Setenv(name, "synthetic-"+name)
			}
			zotToken, harborToken := "synthetic-TEST_SHARED", "synthetic-TEST_SHARED"
			if mode != "shared" {
				cfg.Sources[0].Providers[1].WebhookTokenEnv = "TEST_HARBOR"
				harborToken = "synthetic-TEST_HARBOR"
			}
			if mode == "independent" {
				cfg.Sources[0].Providers[0].WebhookTokenEnv = "TEST_ZOT"
				zotToken = "synthetic-TEST_ZOT"
			}
			cfg.Policies = nil
			for _, prefix := range []string{"work", "public"} {
				cfg.Policies = append(cfg.Policies, config.Policy{ID: prefix, Source: "source", Enabled: true, Repositories: []string{prefix + "/**"}, Destinations: []config.Destination{{Target: "target", StripPrefix: prefix + "/"}}, Notify: []string{"release"}})
			}
			dig, _ := source.image("provider-pipeline", nil)
			source.tag("work", dig)
			source.tag("public", dig)
			svc := openTest(t, cfg, nil)
			var logs bytes.Buffer
			api := httpapi.New(cfg, svc, slog.New(slog.NewJSONHandler(&logs, nil)))
			post := func(provider, prefix, token string, sequence int) int {
				body := fmt.Sprintf(`{"specversion":"1.0","id":"%s-%d","source":"https://hub.example.invalid","type":"zotregistry.image.updated","data":{"name":%q,"reference":%q,"digest":%q,"mediaType":"application/vnd.oci.image.index.v1+json"}}`, prefix, sequence, prefix+"/demo", prefix, dig)
				if provider == "harbor" {
					body = fmt.Sprintf(`{"type":"PUSH_ARTIFACT","occur_at":%d,"event_data":{"repository":{"name":"demo","namespace":%q,"repo_full_name":%q},"resources":[{"tag":%q,"digest":%q}]}}`, sequence, prefix, prefix+"/demo", prefix, dig)
				}
				r := httptest.NewRequest("POST", "/v1/events/"+provider+"/source", strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer "+token)
				media := "application/json"
				if provider == "zot" {
					media = "application/cloudevents+json"
				}
				r.Header.Set("Content-Type", media)
				w := httptest.NewRecorder()
				api.ServeHTTP(w, r)
				return w.Code
			}
			// The same handler/config receives Zot and Harbor for both source-only policies.
			for _, prefix := range []string{"work", "public"} {
				if code := post("zot", prefix, zotToken, 1); code != 202 {
					t.Fatalf("zot: %d", code)
				}
				if code := post("harbor", prefix, harborToken, 1); code != 202 {
					t.Fatalf("harbor: %d", code)
				}
			}
			if mode != "shared" {
				if post("harbor", "work", "synthetic-TEST_SHARED", 2) != 401 || post("zot", "work", harborToken, 2) != 401 {
					t.Fatal("provider override accepted wrong token")
				}
			}
			if mode == "independent" && post("harbor", "work", zotToken, 2) != 401 {
				t.Fatal("cross-provider token accepted")
			}
			for range 4 {
				runStep(t, svc.eventStep)
			}
			var wg sync.WaitGroup
			for range 20 {
				wg.Go(func() {
					if err := svc.queueObservation(t.Context(), tagKey{"source", "work/demo", "work"}, false); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			for range 2 {
				wg.Go(func() {
					if worked, err := svc.taskStep(t.Context()); !worked || err != nil {
						t.Errorf("worked=%v err=%v", worked, err)
					}
				})
			}
			wg.Wait()
			var tasks, notices, providers int
			if err := svc.db.QueryRow(`SELECT (SELECT count(*) FROM target_tasks), (SELECT count(*) FROM notifications), (SELECT count(DISTINCT provider) FROM events)`).Scan(&tasks, &notices, &providers); err != nil || tasks != 2 || notices != 2 || providers != 2 {
				t.Fatalf("tasks=%d notices=%d providers=%d err=%v", tasks, notices, providers, err)
			}
			target.mu.Lock()
			defer target.mu.Unlock()
			if len(target.published) != 2 || target.tags["work"] != dig || target.tags["public"] != dig {
				t.Fatalf("OCI target tags=%v writes=%v", target.tags, target.published)
			}
			for _, token := range []string{"synthetic-TEST_SHARED", zotToken, harborToken} {
				if strings.Contains(logs.String(), token) {
					t.Fatal("token leaked in request log")
				}
			}
			t.Logf("two policies, two providers, 20 concurrent observations: 2 durable tasks, 2 notices, 2 tag PUTs; digest=%s", dig)
		})
	}
}

func TestTagMovesAfterCheckReadsOnlyPinnedDigest(t *testing.T) {
	source, _ := fakeRegistry(t)
	a, _ := source.image("A", nil)
	b, _ := source.image("B", nil)
	source.tag("stable", a)
	var heads atomic.Int64
	var readsMu sync.Mutex
	var reads []string
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.Contains(r.URL.Path, "/manifests/") {
			readsMu.Lock()
			reads = append(reads, r.URL.Path)
			readsMu.Unlock()
		}
		source.serve(w, r)
		if r.Method == "HEAD" && strings.HasSuffix(r.URL.Path, "/manifests/stable") && heads.Add(1) == 2 {
			// queue observation was HEAD 1; move immediately after the execution precheck response.
			source.tag("stable", b)
		}
	}))
	t.Cleanup(endpoint.Close)
	target, dst := fakeRegistry(t)
	cfg := testConfig(t, config.Registry{Host: strings.TrimPrefix(endpoint.URL, "http://"), PlainHTTP: true}, dst)
	s := openTest(t, cfg, nil)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	var state string
	if err := s.db.QueryRow(`SELECT state FROM target_tasks WHERE id=1`).Scan(&state); err != nil || state != "superseded" {
		t.Fatalf("old state=%s err=%v", state, err)
	}
	runStep(t, s.taskStep)
	target.mu.Lock()
	defer target.mu.Unlock()
	if target.tags["stable"] != b || len(target.published) != 1 || target.published[0] != b || target.manifests[a] == nil {
		t.Fatalf("unpinned read or stale publish: tags=%v writes=%v copied A=%v", target.tags, target.published, target.manifests[a] != nil)
	}
	readsMu.Lock()
	defer readsMu.Unlock()
	for _, path := range reads {
		if !strings.Contains(path, "/manifests/sha256:") {
			t.Fatalf("mutable content read: %s", path)
		}
	}
	t.Logf("tag moved A=%s to B=%s after check; copied A by digest, published only B; immutable GETs=%v", a, b, reads)
}

func TestProviderSwitchHistoricalRetryDoesNotOverwrite(t *testing.T) {
	source, src := fakeRegistry(t)
	target, dst := fakeRegistry(t)
	a, _ := source.image("historical A", nil)
	b, _ := source.image("current B", nil)
	source.tag("stable", a)
	cfg := testConfig(t, src, dst)
	s, err := Open(t.Context(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	target.mu.Lock()
	target.unavailable = true
	target.mu.Unlock()
	runStep(t, s.taskStep)
	var state string
	if err := s.db.QueryRow(`SELECT state FROM target_tasks WHERE id=1`).Scan(&state); err != nil || state != "retry_wait" {
		t.Fatalf("state=%s err=%v", state, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Sources[0].Providers = []config.Provider{{Type: config.SourceHarbor, WebhookTokenEnv: "TEST_HARBOR"}}
	source.tag("stable", b)
	target.mu.Lock()
	target.unavailable = false
	target.mu.Unlock()
	s = openTest(t, cfg, nil)
	if err := execute(t.Context(), s.db, `UPDATE target_tasks SET next_at=0`); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	runStep(t, s.taskStep)
	if err := s.db.QueryRow(`SELECT state FROM target_tasks WHERE id=1`).Scan(&state); err != nil || state != "superseded" {
		t.Fatalf("historical state=%s err=%v", state, err)
	}
	target.mu.Lock()
	defer target.mu.Unlock()
	if target.tags["stable"] != b || len(target.published) != 1 || target.published[0] != b || target.manifests[a] != nil {
		t.Fatalf("historical retry wrote stale content: tags=%v writes=%v copied A=%v", target.tags, target.published, target.manifests[a] != nil)
	}
	t.Logf("persisted retry A=%s superseded after provider switch; target has B=%s, 1 tag PUT, no old content copy", a, b)
}

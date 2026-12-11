package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
	"registry-sync/internal/notify"
)

const oci = "application/vnd.oci.image."

type fixtureDescriptor struct {
	MediaType string   `json:"mediaType"`
	Digest    string   `json:"digest"`
	Size      int      `json:"size"`
	URLs      []string `json:"urls,omitempty"`
}

type fixtureRegistry struct {
	mu          sync.Mutex
	manifests   map[string][]byte
	blobs       map[string][]byte
	tags        map[string]string
	published   []string
	deny        bool
	denyPut     bool
	dropPublish bool
	unavailable bool
}

func fakeRegistry(t *testing.T) (*fixtureRegistry, config.Registry) {
	t.Helper()
	r := &fixtureRegistry{manifests: map[string][]byte{}, blobs: map[string][]byte{}, tags: map[string]string{}}
	h := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(h.Close)
	return r, config.Registry{Host: strings.TrimPrefix(h.URL, "http://"), PlainHTTP: true}
}

func digestOf(body []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(body)) }

func (r *fixtureRegistry) image(seed string, urls []string) (string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var manifests []fixtureDescriptor
	var blobs []string
	for _, arch := range []string{"amd64", "arm64"} {
		conf := []byte(fmt.Sprintf(`{"architecture":%q,"os":"linux"}`, arch))
		layer := []byte(seed + arch)
		cd, ld := digestOf(conf), digestOf(layer)
		r.blobs[cd], r.blobs[ld] = conf, layer
		m, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": oci + "manifest.v1+json",
			"config": fixtureDescriptor{oci + "config.v1+json", cd, len(conf), nil},
			"layers": []fixtureDescriptor{{oci + "layer.v1.tar", ld, len(layer), urls}}})
		dig := digestOf(m)
		r.manifests[dig] = m
		manifests = append(manifests, fixtureDescriptor{oci + "manifest.v1+json", dig, len(m), nil})
		blobs = append(blobs, ld)
	}
	m, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": oci + "index.v1+json", "manifests": manifests})
	dig := digestOf(m)
	r.manifests[dig] = m
	return dig, blobs
}

func (r *fixtureRegistry) tag(tag, digest string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tags[tag] = digest
}

func (r *fixtureRegistry) serve(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unavailable {
		http.Error(w, "fixture service unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.deny || (r.denyPut && q.Method == http.MethodPut) {
		http.Error(w, "secret response body", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch q.URL.Path {
	case "/v2/":
		io.WriteString(w, `{}`)
		return
	case "/v2/_catalog":
		if q.URL.Query().Get("last") == "absent" {
			io.WriteString(w, `{"repositories":["demo"]}`)
		} else {
			w.Header().Set("Link", `</v2/_catalog?last=absent&n=1>; rel="next"`)
			io.WriteString(w, `{"repositories":["absent"]}`)
		}
		return
	case "/v2/absent/tags/list":
		io.WriteString(w, `{"name":"absent","tags":[]}`)
		return
	case "/v2/demo/tags/list":
		if q.URL.Query().Get("last") == "alpha" {
			io.WriteString(w, `{"name":"demo","tags":["stable"]}`)
		} else {
			w.Header().Set("Link", `</v2/demo/tags/list?last=alpha&n=1>; rel="next"`)
			io.WriteString(w, `{"name":"demo","tags":["alpha"]}`)
		}
		return
	case "/v2/demo/blobs/uploads/":
		if q.Method == http.MethodPost {
			w.Header().Set("Location", "/v2/demo/blobs/uploads/1")
			w.WriteHeader(http.StatusAccepted)
			return
		}
	case "/v2/demo/blobs/uploads/1":
		if q.Method == http.MethodPut {
			body, _ := io.ReadAll(q.Body)
			d := digestOf(body)
			if q.URL.Query().Get("digest") != d {
				http.Error(w, "bad upload", 400)
				return
			}
			r.blobs[d] = body
			w.Header().Set("Docker-Content-Digest", d)
			w.WriteHeader(http.StatusCreated)
			return
		}
	}
	if d, ok := strings.CutPrefix(q.URL.Path, "/v2/demo/manifests/"); ok {
		if q.Method == http.MethodPut {
			body, _ := io.ReadAll(q.Body)
			dig := digestOf(body)
			r.manifests[dig] = body
			if !strings.Contains(d, ":") {
				r.tags[d] = dig
				r.published = append(r.published, dig)
				if r.dropPublish {
					r.dropPublish = false
					conn, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						_ = conn.Close()
					}
					return
				}
			}
			w.Header().Set("Docker-Content-Digest", dig)
			w.WriteHeader(http.StatusCreated)
			return
		}
		if !strings.Contains(d, ":") {
			d = r.tags[d]
		}
		if body := r.manifests[d]; body != nil {
			var m struct {
				MediaType string `json:"mediaType"`
			}
			_ = json.Unmarshal(body, &m)
			w.Header().Set("Content-Type", m.MediaType)
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Header().Set("Docker-Content-Digest", d)
			w.Write(body)
			return
		}
	}
	if d, ok := strings.CutPrefix(q.URL.Path, "/v2/demo/blobs/"); ok {
		if body := r.blobs[d]; body != nil {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Header().Set("Docker-Content-Digest", d)
			w.Write(body)
			return
		}
	}
	http.NotFound(w, q)
}

func testConfig(t *testing.T, src, dst config.Registry) *config.Config {
	src.ID, dst.ID = "source", "target"
	return &config.Config{Version: 1, Storage: config.Storage{Path: filepath.Join(t.TempDir(), "queue.db")},
		Workers:   config.Workers{Sync: 2, Notify: 1, TaskTimeout: 3 * time.Second, MaxAttempts: 3, RetryBase: time.Millisecond, RetryMax: time.Second},
		Reconcile: config.Reconcile{Enabled: true, Interval: time.Hour},
		Sources:   []config.Source{{Registry: src, EventTypePrefix: "zotregistry"}}, Targets: []config.Target{{Registry: dst}},
		Channels: []config.Channel{{ID: "release"}},
		Policies: []config.Policy{{ID: "p", Source: src.ID, Enabled: true, Repositories: []string{"demo"}, Include: []string{"stable"},
			Destinations: []config.Destination{{Target: dst.ID}}, Notify: []string{"release"}}}}
}

func openTest(t *testing.T, cfg *config.Config, sender model.Sender) *Service {
	t.Helper()
	s, err := Open(t.Context(), cfg, sender, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func runStep(t *testing.T, step func(context.Context) (bool, error)) {
	t.Helper()
	if worked, err := step(t.Context()); !worked || err != nil {
		t.Fatalf("worked=%v err=%v", worked, err)
	}
}

func TestDurableMigrationAndEventIdentity(t *testing.T) {
	cfg := testConfig(t, config.Registry{}, config.Registry{})
	cfg.Storage.Path = filepath.Join(t.TempDir(), "data", "queue.db")
	s := openTest(t, cfg, nil)
	if _, err := os.Stat(cfg.Storage.Path); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(t.Context(), cfg.Storage.Path); err == nil {
		t.Fatal("second process acquired lock")
	}
	if _, err := Open(t.Context(), cfg, nil, nil); err == nil {
		t.Fatal("second service acquired lock")
	}
	e := model.Event{ID: "1", SourceID: "source", Source: "zotregistry.dev", Type: "zotregistry.image.updated", Repository: "demo", Reference: "stable", Hash: "a"}
	if dup, err := s.Submit(t.Context(), e); dup || err != nil {
		t.Fatalf("%v %v", dup, err)
	}
	if dup, err := s.Submit(t.Context(), e); !dup || err != nil {
		t.Fatalf("%v %v", dup, err)
	}
	e.Hash = "b"
	if _, err := s.Submit(t.Context(), e); !errors.Is(err, model.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if err := execute(t.Context(), s.db, `UPDATE events SET state='processing',attempts=1`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(t.Context(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	var state string
	var attempt int
	if err := s2.db.QueryRow(`SELECT state,attempts FROM events`).Scan(&state, &attempt); err != nil || state != "retry_wait" || attempt != 0 {
		t.Fatalf("%s/%d %v", state, attempt, err)
	}
}

func TestPagedCopyRollbackAndRepair(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	var notices []string
	s := openTest(t, cfg, func(_ context.Context, channel string, notice model.Notification) error {
		notices = append(notices, channel+" "+notify.RenderText(notice, notify.Options{}))
		return nil
	})
	a, blobs := src.image("one", nil)
	b, _ := src.image("two", nil)
	src.tag("stable", a)
	if err := s.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	runStep(t, s.notificationStep)
	if len(notices) != 1 || !strings.Contains(notices[0], "target (") {
		t.Fatalf("notices %#v", notices)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count FROM reconcile_runs`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("count=%d %v", count, err)
	}
	// The incomplete destination must repair even with the expected root digest.
	dst.mu.Lock()
	delete(dst.blobs, blobs[0])
	dst.mu.Unlock()
	if err := s.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	dst.mu.Lock()
	if dst.blobs[blobs[0]] == nil {
		t.Fatal("layer wasn't repaired")
	}
	dst.mu.Unlock()
	// B is observed but never published when the source has already rolled back to A.
	src.tag("stable", b)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	src.tag("stable", a)
	runStep(t, s.taskStep)
	runStep(t, s.taskStep)
	latest, err := s.Batch(t.Context(), 4)
	if err != nil || latest.State != "succeeded" || latest.Digest != a || latest.Tasks[0].State != "skipped" {
		t.Fatalf("%+v %v", latest, err)
	}
	old, err := s.Batch(t.Context(), 3)
	if err != nil || old.State != "superseded" {
		t.Fatalf("%+v %v", old, err)
	}
	if len(dst.published) != 1 || dst.published[0] != a {
		t.Fatalf("published %v", dst.published)
	}
}

func TestExternalLayersAndPermanentFailureCooldown(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	s := openTest(t, testConfig(t, source, target), nil)
	digest, _ := src.image("foreign", []string{"https://example.invalid/do-not-request"})
	src.tag("stable", digest)
	key := tagKey{"source", "demo", "stable"}
	if err := s.queueObservation(t.Context(), key, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	batch, err := s.Batch(t.Context(), 1)
	if err != nil || batch.Tasks[0].Error != "unsupported_external_layer" {
		t.Fatalf("%+v %v", batch, err)
	}
	if len(dst.blobs) != 0 || len(dst.manifests) != 0 {
		t.Fatal("mirrored an externally backed image")
	}
	digest, _ = src.image("forbidden", nil)
	src.tag("stable", digest)
	if err := s.queueObservation(t.Context(), key, false); err != nil {
		t.Fatal(err)
	}
	dst.mu.Lock()
	dst.deny = true
	dst.mu.Unlock()
	runStep(t, s.taskStep)
	batch, err = s.Batch(t.Context(), 2)
	if err != nil || batch.Tasks[0].Error != "registry_forbidden" || batch.Tasks[0].Attempts != 1 {
		t.Fatalf("%+v %v", batch, err)
	}
	if err := s.queueObservation(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Batch(t.Context(), 3); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("recreated permanent failure: %v", err)
	}
}

func TestUnknownPublishReadBackAfterRestart(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	cfg.Workers.MaxAttempts = 1
	s := openTest(t, cfg, nil)
	dig, _ := src.image("published before disconnect", nil)
	src.tag("stable", dig)
	dst.mu.Lock()
	dst.dropPublish = true
	dst.mu.Unlock()
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	var intent string
	var until int64
	if err := s.db.QueryRow(`SELECT publish_digest,unknown_until FROM destinations`).Scan(&intent, &until); err != nil || intent != dig || until <= now() {
		t.Fatalf("intent=%s until=%d err=%v", intent, until, err)
	}
	first, err := s.Batch(t.Context(), 1)
	if err != nil || first.Tasks[0].State != "retry_wait" {
		t.Fatalf("%+v %v", first, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(t.Context(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := execute(t.Context(), s.db, `UPDATE destinations SET unknown_until=0; UPDATE target_tasks SET next_at=0`); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	batch, err := s.Batch(t.Context(), 1)
	if err != nil || batch.State != "succeeded" || batch.Tasks[0].State != "skipped" || len(dst.published) != 1 {
		t.Fatalf("%+v writes %d err %v", batch, len(dst.published), err)
	}
	metrics := prometheus.NewRegistry()
	metrics.MustRegister(s)
	families, err := metrics.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() == "registry_sync_task_results_total" && len(family.Metric) == 1 {
			return
		}
	}
	t.Fatal("terminal task missing from scrape")
}

func TestRevokedOutboxChannelAfterRestart(t *testing.T) {
	src, source := fakeRegistry(t)
	_, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	s := openTest(t, cfg, nil)
	dig, _ := src.image("notification", nil)
	src.tag("stable", dig)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Policies[0].Notify = nil
	var called bool
	s, err := Open(t.Context(), cfg, func(context.Context, string, model.Notification) error { called = true; return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runStep(t, s.notificationStep)
	var state string
	if err := s.db.QueryRow(`SELECT state FROM notifications`).Scan(&state); err != nil || state != "canceled" || called {
		t.Fatalf("%s called=%v %v", state, called, err)
	}
}

func TestCompetingSourcesIsolateTarget(t *testing.T) {
	a, sourceA := fakeRegistry(t)
	b, sourceB := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	otherTarget, healthy := fakeRegistry(t)
	cfg := testConfig(t, sourceA, target)
	healthy.ID = "healthy"
	cfg.Targets = append(cfg.Targets, config.Target{Registry: healthy})
	sourceB.ID = "other"
	cfg.Sources = append(cfg.Sources, config.Source{Registry: sourceB})
	cfg.Policies = append(cfg.Policies, cfg.Policies[0])
	cfg.Policies[1].ID = "other"
	cfg.Policies[1].Source = "other"
	cfg.Policies[1].Destinations = []config.Destination{{Target: cfg.Targets[0].ID}, {Target: healthy.ID}}
	s := openTest(t, cfg, nil)
	aDigest, _ := a.image("a", nil)
	bDigest, _ := b.image("b", nil)
	a.tag("stable", aDigest)
	b.tag("stable", bDigest)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.queueObservation(t.Context(), tagKey{"other", "demo", "stable"}, false); !errors.Is(err, collision) {
		t.Fatalf("expected conflict, got %v", err)
	}
	runStep(t, s.taskStep)
	batch, err := s.Batch(t.Context(), 1)
	if err != nil || batch.Tasks[0].Error != collision.code || len(dst.published) != 0 {
		t.Fatalf("%+v writes %d err %v", batch, len(dst.published), err)
	}
	runStep(t, s.taskStep)
	second, err := s.Batch(t.Context(), 2)
	if err != nil || second.State != "partial_failed" || len(otherTarget.published) != 1 {
		t.Fatalf("healthy destination did not proceed: %+v writes %d err %v", second, len(otherTarget.published), err)
	}
}

func TestRegistryBearerEndpointDeadlineAndAllowlist(t *testing.T) {
	blockedRequest := make(chan struct{}, 1)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		blockedRequest <- struct{}{}
	}))
	defer other.Close()
	tokenRequest := make(chan struct{}, 1)
	challenges := atomic.Int64{}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenRequest <- struct{}{}
			<-r.Context().Done()
			return
		}
		realm := "http://" + r.Host + "/token"
		if challenges.Add(1) == 1 {
			realm = other.URL + "/token"
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+realm+`",service="registry"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer fixture.Close()
	cfg := config.Registry{Host: strings.TrimPrefix(fixture.URL, "http://"), PlainHTTP: true}
	r, err := newRegistry(cfg, 120*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	rf, err := r.reference("demo", "stable")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.head(t.Context(), rf); err == nil {
		t.Fatal("untrusted token service accepted")
	}
	select {
	case <-blockedRequest:
		t.Fatal("untrusted token service contacted")
	default:
	}
	// The SDK remembers its challenges. A fresh client exercises the owned token server.
	r, err = newRegistry(cfg, 120*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := r.head(t.Context(), rf); err == nil || time.Since(started) > time.Second {
		t.Fatalf("token deadline not enforced: %v after %v", err, time.Since(started))
	}
	select {
	case <-tokenRequest:
	default:
		t.Fatal("in-scope token request was never sent")
	}
}

func TestSourceAndTargetMayShareID(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	cfg.Targets[0].ID = cfg.Sources[0].ID
	cfg.Policies[0].Destinations[0].Target = cfg.Sources[0].ID
	s := openTest(t, cfg, nil)
	dig, _ := src.image("shared ID", nil)
	src.tag("stable", dig)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	batch, err := s.Batch(t.Context(), 1)
	if err != nil || batch.State != "succeeded" || len(dst.published) != 1 {
		t.Fatalf("%+v writes %d err %v", batch, len(dst.published), err)
	}
}

func TestNotificationSettlementFailureStopsSchedulerWithoutResending(t *testing.T) {
	src, source := fakeRegistry(t)
	_, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	var sent atomic.Int32
	s := openTest(t, cfg, func(context.Context, string, model.Notification) error { sent.Add(1); return nil })
	dig, _ := src.image("settlement", nil)
	src.tag("stable", dig)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	if err := execute(t.Context(), s.db, `CREATE TRIGGER broken_settle BEFORE UPDATE ON notifications WHEN NEW.state='sent'
		BEGIN SELECT RAISE(ABORT,'fixture disk write failed'); END`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("scheduler did not stop")
	}
	if err := s.Ready(t.Context()); !errors.Is(err, errNotReady) || sent.Load() != 1 {
		t.Fatalf("ready=%v sends=%d", err, sent.Load())
	}
	var state string
	if err := s.db.QueryRow(`SELECT state FROM notifications`).Scan(&state); err != nil || state != "sending" {
		t.Fatalf("state=%s err=%v", state, err)
	}
}

func TestChannelRecoveryWaitsForAllAuthorizedTargets(t *testing.T) {
	src, source := fakeRegistry(t)
	dstA, targetA := fakeRegistry(t)
	dstB, targetB := fakeRegistry(t)
	cfg := testConfig(t, source, targetA)
	targetB.ID = "second"
	cfg.Targets = append(cfg.Targets, config.Target{Registry: targetB})
	cfg.Channels = append(cfg.Channels, config.Channel{ID: "only-a"})
	policyB := cfg.Policies[0]
	policyB.ID = "second"
	policyB.Destinations = []config.Destination{{Target: targetB.ID}}
	cfg.Policies[0].Notify = []string{"release", "only-a"}
	cfg.Policies = append(cfg.Policies, policyB)
	s := openTest(t, cfg, nil)
	dig, _ := src.image("recovery", nil)
	src.tag("stable", dig)
	key := tagKey{"source", "demo", "stable"}
	dstA.deny, dstB.deny = true, true
	if err := s.queueObservation(t.Context(), key, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	runStep(t, s.taskStep)
	unlockTarget := func(id string, fixture *fixtureRegistry) {
		t.Helper()
		fixture.mu.Lock()
		fixture.deny = false
		fixture.mu.Unlock()
		if err := execute(t.Context(), s.db, `UPDATE destinations SET cooldown_until=0 WHERE target=?`, id); err != nil {
			t.Fatal(err)
		}
	}
	unlockTarget("target", dstA)
	if err := s.queueObservation(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	if text, err := s.notice(t.Context(), 2, "release"); err != nil || strings.Contains(text, "镜像同步已恢复") {
		t.Fatalf("shared channel reported partial recovery: %q %v", text, err)
	}
	if text, err := s.notice(t.Context(), 2, "only-a"); err != nil || !strings.Contains(text, "镜像同步已恢复") || strings.Contains(text, "second (") {
		t.Fatalf("dedicated channel recovery invalid: %q %v", text, err)
	}
	unlockTarget("second", dstB)
	dstB.mu.Lock()
	dstB.denyPut = true
	dstB.mu.Unlock()
	if err := s.queueObservation(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	failed, err := s.Batch(t.Context(), 3)
	if err != nil || failed.State != "failed" {
		t.Fatalf("expected second repair failure: %+v %v", failed, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(t.Context(), cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	unlockTarget("second", dstB)
	dstB.mu.Lock()
	dstB.denyPut = false
	dstB.mu.Unlock()
	if err := s.queueObservation(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	if text, err := s.notice(t.Context(), 4, "release"); err != nil || !strings.Contains(text, "镜像同步已恢复") || !strings.Contains(text, "已恢复此前失败批次：1, 3") {
		t.Fatalf("shared channel missed full recovery: %q %v", text, err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM channel_failures WHERE channel='release' AND recovered_by=4`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("recovery links %d err %v", count, err)
	}
}

func TestUpgradeV1PreservesQueue(t *testing.T) {
	cfg := testConfig(t, config.Registry{}, config.Registry{})
	db, lock, err := openDB(t.Context(), cfg.Storage.Path, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := execute(t.Context(), db, initialSchema); err != nil {
		t.Fatal(err)
	}
	if err := execute(t.Context(), db, `CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,checksum TEXT NOT NULL,applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := execute(t.Context(), db, `INSERT INTO schema_migrations VALUES(1,?,0)`, checksum(initialSchema)); err != nil {
		t.Fatal(err)
	}
	if err := execute(t.Context(), db, `INSERT INTO events(source,ce_source,ce_id,type,repository,reference,digest,hash,state,created_at) VALUES ('source','ce','evt','type','demo','stable','','hash','pending',0)`); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Close(), lock.Close()); err != nil {
		t.Fatal(err)
	}
	s := openTest(t, cfg, nil)
	var version int
	if err := s.db.QueryRow(`SELECT max(version) FROM schema_migrations`).Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("schema=%d err=%v", version, err)
	}
	var id string
	if err := s.db.QueryRow(`SELECT ce_id FROM events`).Scan(&id); err != nil || id != "evt" {
		t.Fatalf("event=%s err=%v", id, err)
	}
}

func TestTransientFailureCanRecoverAfterConfiguredBackoff(t *testing.T) {
	src, source := fakeRegistry(t)
	dst, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	cfg.Workers.MaxAttempts = 1
	s := openTest(t, cfg, nil)
	dig, _ := src.image("transient recovery", nil)
	src.tag("stable", dig)
	dst.mu.Lock()
	dst.unavailable = true
	dst.mu.Unlock()
	key := tagKey{"source", "demo", "stable"}
	if err := s.queueObservation(t.Context(), key, false); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	failed, err := s.Batch(t.Context(), 1)
	if err != nil || failed.State != "failed" || failed.Tasks[0].Error != "registry_unavailable" {
		t.Fatalf("batch=%+v err=%v", failed, err)
	}
	var until int64
	if err := s.db.QueryRow(`SELECT cooldown_until FROM destinations`).Scan(&until); err != nil || until <= now() || until > now()+cfg.Workers.RetryMax.Milliseconds() {
		t.Fatalf("cooldown=%d now=%d err=%v", until, now(), err)
	}
	dst.mu.Lock()
	dst.unavailable = false
	dst.mu.Unlock()
	if err := s.queueObservation(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Batch(t.Context(), 2); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("repaired while cooldown active: %v", err)
	}
	if err := execute(t.Context(), s.db, `UPDATE destinations SET cooldown_until=0`); err != nil {
		t.Fatal(err)
	}
	if err := s.queueObservation(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	runStep(t, s.taskStep)
	b, err := s.Batch(t.Context(), 2)
	if err != nil || b.State != "succeeded" {
		t.Fatalf("batch=%+v err=%v", b, err)
	}
}

func TestQueueDepthReportsZeroWhenEmptyAndAfterDrain(t *testing.T) {
	s := openTest(t, testConfig(t, config.Registry{}, config.Registry{}), nil)
	metrics := prometheus.NewRegistry()
	metrics.MustRegister(s)
	check := func(pending float64) {
		t.Helper()
		families, err := metrics.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, family := range families {
			if family.GetName() != "registry_sync_queue_depth" {
				continue
			}
			if len(family.Metric) != 10 {
				t.Fatalf("got %d queue depth series, want 10", len(family.Metric))
			}
			foundPending := false
			for _, metric := range family.Metric {
				labels := make(map[string]string)
				for _, label := range metric.Label {
					labels[label.GetName()] = label.GetValue()
				}
				want := float64(0)
				if labels["queue"] == "events" && labels["state"] == "pending" {
					foundPending, want = true, pending
				}
				if got := metric.GetGauge().GetValue(); got != want {
					t.Fatalf("queue depth %v = %v, want %v", labels, got, want)
				}
			}
			if !foundPending {
				t.Fatal("pending event series missing")
			}
			return
		}
		t.Fatal("queue depth metric missing")
	}
	check(0)
	e := model.Event{ID: "queued", SourceID: "source", Type: "zotregistry.image.updated", Repository: "demo", Reference: "stable"}
	if _, err := s.Submit(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := execute(t.Context(), s.db, `UPDATE events SET state='processed' WHERE ce_id=?`, e.ID); err != nil {
		t.Fatal(err)
	}
	check(0)
}

// Keep the textual assertions for existing authorization and recovery regression cases.
func (s *Service) notice(ctx context.Context, id int64, channel string) (string, error) {
	n, err := s.notification(ctx, id, channel)
	if err != nil || n == nil {
		return "", err
	}
	return notify.RenderText(*n, notify.Options{}), nil
}

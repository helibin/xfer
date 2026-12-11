package service

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"registry-sync/internal/model"
)

func TestSyncLifecycleLogs(t *testing.T) {
	for _, tc := range []struct {
		name, state, code, level string
		deny, unavailable        bool
		attempts                 int
	}{
		{name: "success", state: "succeeded", level: "INFO", attempts: 3},
		{name: "permanent failure", state: "failed", code: "registry_forbidden", level: "ERROR", deny: true, attempts: 3},
		{name: "retry", state: "retry_wait", code: "registry_unavailable", level: "WARN", unavailable: true, attempts: 3},
		{name: "exhausted", state: "failed", code: "registry_unavailable", level: "ERROR", unavailable: true, attempts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, source := fakeRegistry(t)
			dst, target := fakeRegistry(t)
			cfg := testConfig(t, source, target)
			cfg.Reconcile.Enabled = false
			cfg.Workers.MaxAttempts = tc.attempts
			s := openTest(t, cfg, nil)
			var logs bytes.Buffer
			s.logger = slog.New(slog.NewJSONHandler(&logs, nil))
			digest, _ := src.image("logging fixture", nil)
			src.tag("stable", digest)
			dst.deny, dst.unavailable = tc.deny, tc.unavailable
			event := model.Event{ID: "log-test", SourceID: "source", Source: "zotregistry.dev", Type: "zotregistry.image.updated", Repository: "demo", Reference: "stable", Hash: "log-test"}
			if _, err := s.Submit(t.Context(), event); err != nil {
				t.Fatal(err)
			}
			runStep(t, s.eventStep)
			runStep(t, s.taskStep)
			entries := map[string]map[string]any{}
			for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
				var entry map[string]any
				if err := json.Unmarshal([]byte(line), &entry); err != nil {
					t.Fatal(err)
				}
				name, _ := entry["msg"].(string)
				entries[name] = entry
			}
			if entries["event_processed"]["state"] != "processed" || entries["sync_task_started"]["tag"] != "stable" {
				t.Fatalf("missing event/start log: %s", logs.String())
			}
			finished := entries["sync_task_finished"]
			if finished["state"] != tc.state || finished["level"] != tc.level || finished["batch_id"] != float64(1) || finished["task_id"] != float64(1) || finished["source"] != "source" || finished["repository"] != "demo" || finished["tag"] != "stable" || finished["digest"] != digest || finished["target"] != "target" || finished["target_repository"] != "demo" || finished["attempt"] != float64(1) {
				t.Fatalf("incorrect sync result: %s", logs.String())
			}
			if tc.code != "" && finished["error_code"] != tc.code {
				t.Fatalf("missing safe error code: %s", logs.String())
			}
			if tc.state == "retry_wait" && finished["next_retry_at"] == nil {
				t.Fatalf("missing retry schedule: %s", logs.String())
			}
			batch, err := s.Batch(t.Context(), 1)
			if err != nil || len(batch.Tasks) != 1 || batch.Tasks[0].State != tc.state {
				t.Fatalf("log differs from committed state: %+v %v", batch, err)
			}
			if strings.Contains(logs.String(), "secret response body") || strings.Contains(logs.String(), "fixture service unavailable") {
				t.Fatalf("registry response leaked: %s", logs.String())
			}
		})
	}
}

func TestIgnoredSyncLogs(t *testing.T) {
	src, source := fakeRegistry(t)
	_, target := fakeRegistry(t)
	cfg := testConfig(t, source, target)
	cfg.Reconcile.Enabled = false
	s := openTest(t, cfg, nil)
	var logs bytes.Buffer
	s.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	digest, _ := src.image("ignored fixture", nil)
	for _, reference := range []string{digest, "latest"} {
		event := model.Event{ID: reference, SourceID: "source", Source: "zotregistry.dev", Type: "zotregistry.image.updated", Repository: "demo", Reference: reference, Hash: reference}
		if _, err := s.Submit(t.Context(), event); err != nil {
			t.Fatal(err)
		}
		runStep(t, s.eventStep)
	}
	for _, reason := range []string{"digest_reference_requires_reconcile", "no_matching_policy"} {
		if !strings.Contains(logs.String(), `"reason":"`+reason+`"`) {
			t.Fatalf("missing ignore reason %s: %s", reason, logs.String())
		}
	}
	if strings.Contains(logs.String(), "sync_task_started") {
		t.Fatalf("ignored event started sync: %s", logs.String())
	}
	logs.Reset()
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "latest"}, true); err != nil {
		t.Fatal(err)
	}
	if logs.Len() != 0 {
		t.Fatalf("reconciliation logged an unmatched historical tag: %s", logs.String())
	}
}

func TestSyncResultNotLoggedWhenSettlementFails(t *testing.T) {
	src, source := fakeRegistry(t)
	_, target := fakeRegistry(t)
	s := openTest(t, testConfig(t, source, target), nil)
	var logs bytes.Buffer
	s.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	digest, _ := src.image("settlement logging", nil)
	src.tag("stable", digest)
	if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
		t.Fatal(err)
	}
	if err := execute(t.Context(), s.db, `CREATE TRIGGER reject_settlement BEFORE UPDATE ON target_tasks BEGIN SELECT RAISE(ABORT,'fixture settlement rejected'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.finishTask(t.Context(), task{id: 1, batch: 1}, outcome{state: "succeeded"}); err == nil {
		t.Fatal("settlement unexpectedly succeeded")
	}
	if logs.Len() != 0 {
		t.Fatalf("uncommitted sync result logged: %s", logs.String())
	}
	batch, err := s.Batch(t.Context(), 1)
	if err != nil || len(batch.Tasks) != 1 || batch.Tasks[0].State != "pending" {
		t.Fatalf("failed settlement changed task: %+v %v", batch, err)
	}
}

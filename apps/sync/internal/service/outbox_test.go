package service

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
	"registry-sync/internal/notify"
)

func TestNoticeSummaryDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, acr, tcr, code, title string
		hideACR, suppressed         bool
	}{
		{name: "all skipped suppressed", acr: "skipped", tcr: "skipped", suppressed: true},
		{name: "ownership conflict", acr: "failed", tcr: "succeeded", code: "destination_ownership_conflict", title: "镜像同步冲突"},
		{name: "all succeeded", acr: "succeeded", tcr: "succeeded", title: "镜像同步成功"},
		{name: "already consistent counts as success", acr: "skipped", tcr: "succeeded", title: "镜像同步成功"},
		{name: "partial success", acr: "failed", tcr: "succeeded", code: "registry_endpoint_blocked", title: "镜像同步部分失败"},
		{name: "all failed", acr: "failed", tcr: "failed", code: "registry_unauthorized", title: "镜像同步失败"},
		{name: "unknown error is redacted", acr: "failed", tcr: "succeeded", code: "private-credential-fixture", title: "镜像同步部分失败"},
		{name: "revoked target excluded from count", acr: "failed", tcr: "succeeded", code: "registry_endpoint_blocked", hideACR: true, title: "镜像同步成功"},
		{name: "superseded success suppressed", acr: "superseded", tcr: "succeeded", suppressed: true},
		{name: "canceled success suppressed", acr: "canceled", tcr: "succeeded", suppressed: true},
		{name: "remaining failure retained", acr: "superseded", tcr: "failed", code: "registry_endpoint_blocked", title: "镜像同步失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, source := fakeRegistry(t)
			_, target := fakeRegistry(t)
			cfg := testConfig(t, source, target)
			cfg.Targets[0].ID = "acr"
			target.ID = "tcr"
			cfg.Targets = append(cfg.Targets, config.Target{Registry: target})
			cfg.Policies[0].Destinations = []config.Destination{{Target: "acr"}, {Target: "tcr"}}
			var delivered string
			s := openTest(t, cfg, func(_ context.Context, channel string, notice model.Notification) error {
				if channel != "release" {
					t.Fatalf("unexpected channel %s", channel)
				}
				delivered = notify.RenderText(notice, notify.Options{})
				return nil
			})
			digest, _ := src.image("notification summary", nil)
			src.tag("stable", digest)
			if err := s.queueObservation(t.Context(), tagKey{"source", "demo", "stable"}, false); err != nil {
				t.Fatal(err)
			}
			for target, state := range map[string]string{"acr": tc.acr, "tcr": tc.tcr} {
				if err := execute(t.Context(), s.db, `UPDATE target_tasks SET state=?,error=? WHERE target=?`, state, tc.code, target); err != nil {
					t.Fatal(err)
				}
			}
			if tc.hideACR {
				cfg.Policies[0].Destinations = cfg.Policies[0].Destinations[1:]
			}
			if err := transaction(t.Context(), s.db, func(tx *sql.Tx) error { return s.finishBatch(t.Context(), tx, 1) }); err != nil {
				t.Fatal(err)
			}
			runStep(t, s.notificationStep)
			if tc.suppressed {
				if delivered != "" {
					t.Fatalf("stale result sent: %s", delivered)
				}
				var state string
				if err := s.db.QueryRow(`SELECT state FROM notifications`).Scan(&state); err != nil || state != "canceled" {
					t.Fatalf("suppressed outbox was not settled: %s %v", state, err)
				}
				return
			}
			if !strings.Contains(delivered, tc.title) || !strings.Contains(delivered, source.Host+"/demo:stable") || !strings.Contains(delivered, "#1") {
				t.Fatalf("unexpected summary: %s", delivered)
			}
			if tc.hideACR && strings.Contains(delivered, "acr (") {
				t.Fatalf("revoked target leaked: %s", delivered)
			}
			if tc.name == "partial success" && (!strings.Contains(delivered, "仓库访问端点被安全策略拦截") || !strings.Contains(delivered, "registry_endpoint_blocked")) {
				t.Fatalf("missing safe failure details: %s", delivered)
			}
			if tc.name == "unknown error is redacted" && (strings.Contains(delivered, tc.code) || !strings.Contains(delivered, "unknown_error")) {
				t.Fatalf("uncontrolled error exposed: %s", delivered)
			}
		})
	}
}

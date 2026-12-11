package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

func TestVendorSignatures(t *testing.T) {
	now := time.UnixMilli(1599360473123)
	endpoint, _ := url.Parse("https://notify.invalid/bot?access_token=fixture")
	feishu := bot{vendor: "feishu", secret: "fixture-secret", endpoint: *endpoint}
	target, body := feishu.payload(now, fixtureNotice())
	var feishuBody struct{ Timestamp, Sign string }
	if err := json.Unmarshal(body, &feishuBody); err != nil {
		t.Fatal(err)
	}
	if target != endpoint.String() || feishuBody.Timestamp != "1599360473" || feishuBody.Sign != "HIcEaU1WCovPqjRiRKRolPDXnB9tveoDAg/OMhGINHc=" {
		t.Fatalf("incorrect Feishu signing payload: %s", body)
	}
	ding := bot{vendor: "dingtalk", secret: "fixture-secret", endpoint: *endpoint}
	target, body = ding.payload(now, fixtureNotice())
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("access_token") != "fixture" || q.Get("timestamp") != "1599360473123" || q.Get("sign") != "pEjkZRqG7lUkn9HfMW1l4SPCxDUX99L1ZRjmRkKX53k=" || !strings.Contains(string(body), `"msgtype":"markdown"`) {
		t.Fatalf("incorrect DingTalk query or payload: %s %s", u.RawQuery, body)
	}
}

func TestUnsignedFeishuDelivery(t *testing.T) {
	var received atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if _, exists := body["sign"]; exists {
			t.Error("unsigned webhook included sign")
		}
		if _, exists := body["timestamp"]; exists {
			t.Error("unsigned webhook included timestamp")
		}
		if string(body["msg_type"]) != `"interactive"` || len(body["card"]) == 0 {
			t.Error("incorrect unsigned Feishu message")
		}
		received.Store(true)
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer server.Close()
	t.Setenv("NOTIFY_FIXTURE_URL", server.URL)
	t.Setenv("NOTIFY_FIXTURE_SECRET", "")
	cfg := &config.Config{Channels: []config.Channel{{ID: "test", Type: "feishu", WebhookEnv: "NOTIFY_FIXTURE_URL"}}}
	if err := newSender(cfg, server.Client())(context.Background(), "test", fixtureNotice()); err != nil || !received.Load() {
		t.Fatalf("unsigned delivery: received=%v err=%v", received.Load(), err)
	}
	for _, vendor := range []string{"feishu", "dingtalk"} {
		received.Store(false)
		cfg.Channels[0].Type = vendor
		secretEnv := "NOTIFY_FIXTURE_SECRET"
		cfg.Channels[0].SigningSecretEnv = &secretEnv
		if err := newSender(cfg, server.Client())(context.Background(), "test", fixtureNotice()); err == nil || err.Error() != "notification_channel_unavailable" || received.Load() {
			t.Fatalf("missing configured secret downgraded %s delivery: %v", vendor, err)
		}
	}
}

func TestSendOutcomes(t *testing.T) {
	var redirected atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Store(true) }))
	defer other.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("incorrect webhook request")
		}
		switch r.URL.Path {
		case "/feishu":
			fmt.Fprint(w, `{"code":0}`)
		case "/ding":
			fmt.Fprint(w, `{"errcode":0}`)
		case "/ding-string":
			fmt.Fprint(w, `{"errcode":"0"}`)
		case "/ding-limit":
			fmt.Fprint(w, `{"errcode":410100}`)
		case "/rejected":
			fmt.Fprint(w, `{"errcode":310000,"errmsg":"private-stub-data"}`)
		case "/missing-code":
			fmt.Fprint(w, `{"data":{}}`)
		case "/limit":
			w.WriteHeader(429)
		case "/limit-code":
			fmt.Fprint(w, `{"code":11232}`)
		case "/unavailable":
			w.WriteHeader(503)
		case "/redirect":
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		case "/timeout":
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
				t.Error("timeout request context did not close")
			}
		default:
			t.Error("unexpected webhook path")
		}
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	secretEnv := "NOTIFY_FIXTURE_SECRET"
	cfg := &config.Config{Channels: []config.Channel{{ID: "test", WebhookEnv: "NOTIFY_FIXTURE_URL", SigningSecretEnv: &secretEnv}}}
	t.Setenv("NOTIFY_FIXTURE_SECRET", "fixture-secret")
	for _, tc := range []struct{ name, vendor, want string }{
		{"feishu", "feishu", ""}, {"ding", "dingtalk", ""}, {"ding-string", "dingtalk", ""}, {"ding-limit", "dingtalk", "notification_rate_limited"}, {"rejected", "dingtalk", "notification_rejected"}, {"missing-code", "feishu", "notification_invalid_response"},
		{"limit", "dingtalk", "notification_rate_limited"}, {"limit-code", "feishu", "notification_rate_limited"}, {"unavailable", "feishu", "notification_server_error"},
		{"redirect", "dingtalk", "notification_http_error"}, {"timeout", "feishu", "notification_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NOTIFY_FIXTURE_URL", server.URL+"/"+tc.name+"?access_token=fixture")
			cfg.Channels[0].Type = tc.vendor
			sender := newSender(cfg, client)
			ctx := context.Background()
			if tc.name == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
				defer cancel()
			}
			err := sender(ctx, "test", fixtureNotice())
			if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || err.Error() != tc.want)) {
				t.Fatalf("send got %v, want %q", err, tc.want)
			}
			if tc.name == "ding" {
				pending, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
				defer cancel()
				if err := sender(pending, "test", fixtureNotice()); err == nil || err.Error() != "notification_timeout" {
					t.Fatalf("rate limiter did not honor deadline: %v", err)
				}
			}
		})
	}
	if redirected.Load() {
		t.Fatal("redirect transmitted the webhook request")
	}
}

func fixtureNotice() model.Notification {
	return model.Notification{BatchID: 1, State: "succeeded", Source: model.NoticeRegistry{ID: "zot", Host: "source.invalid"}, Image: "source.invalid/team/demo:v1", Digest: "sha256:abcdef", Targets: []model.NoticeTarget{{Registry: model.NoticeRegistry{ID: "acr", Host: "target.invalid"}, Image: "target.invalid/team/demo:v1", State: "succeeded", Attempts: 1}}}
}

package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

const requestTimeout = 10 * time.Second

type throttle struct {
	mu    sync.Mutex
	until time.Time
}

func (t *throttle) wait(ctx context.Context, spacing time.Duration) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		t.mu.Lock()
		now := time.Now()
		if !now.Before(t.until) {
			t.until = now.Add(spacing)
			t.mu.Unlock()
			return nil
		}
		delay := t.until.Sub(now)
		t.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

type bot struct {
	vendor, secret string
	endpoint       url.URL
	rate           *throttle
	options        Options
}

func New(cfg *config.Config) model.Sender {
	return newSender(cfg, &http.Client{
		Timeout: requestTimeout,
		// Never follow redirects with a signed message, even within the same host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})
}

func newSender(cfg *config.Config, client *http.Client) model.Sender {
	bots := map[string]bot{}
	rates := map[[32]byte]*throttle{}
	for _, ch := range cfg.Channels {
		raw, secret := os.Getenv(ch.WebhookEnv), ""
		if ch.SigningSecretEnv != nil {
			secret = os.Getenv(*ch.SigningSecretEnv)
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			continue
		}
		if (ch.Type != "feishu" || ch.SigningSecretEnv != nil) && secret == "" {
			continue
		}
		key := sha256.Sum256([]byte(u.String()))
		if rates[key] == nil {
			rates[key] = &throttle{}
		}
		bots[ch.ID] = bot{vendor: ch.Type, secret: secret, endpoint: *u, rate: rates[key], options: Options{
			Style: ch.Style, Format: ch.Format, Language: ch.Language, Timezone: ch.Timezone,
			SourceURLs: ch.SourceURLs, TargetURLs: ch.TargetURLs,
		}}
	}
	return func(ctx context.Context, id string, notice model.Notification) error {
		b, ok := bots[id]
		if !ok {
			return errors.New("notification_channel_unavailable")
		}
		var spacing time.Duration
		switch b.vendor {
		case "feishu":
			spacing = 610 * time.Millisecond
		case "dingtalk":
			spacing = 3100 * time.Millisecond
		default:
			return errors.New("notification_channel_unavailable")
		}
		if err := b.rate.wait(ctx, spacing); err != nil {
			return errors.New("notification_timeout")
		}
		endpoint, body := b.payload(time.Now(), notice)
		if len(body) > 20*1024 {
			return errors.New("notification_too_large")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return errors.New("notification_request_invalid")
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			var timeout interface{ Timeout() bool }
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || (errors.As(err, &timeout) && timeout.Timeout()) {
				return errors.New("notification_timeout")
			}
			return errors.New("notification_transport_error")
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			return errors.New("notification_rate_limited")
		}
		if resp.StatusCode >= 500 {
			return errors.New("notification_server_error")
		}
		if resp.StatusCode != http.StatusOK {
			return errors.New("notification_http_error")
		}
		const maxResponse = 16 * 1024
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
		if err != nil || len(raw) > maxResponse {
			return errors.New("notification_invalid_response")
		}
		return response(b.vendor, raw)
	}
}

func sign(key, message string) string {
	h := hmac.New(sha256.New, []byte(key))
	_, _ = io.WriteString(h, message)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func (b bot) payload(now time.Time, notice model.Notification) (string, []byte) {
	payload := Render(notice, b.vendor, b.options)
	if b.vendor == "feishu" {
		if b.secret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			payload["timestamp"] = ts
			payload["sign"] = sign(ts+"\n"+b.secret, "")
		}
		body, _ := json.Marshal(payload)
		return b.endpoint.String(), body
	}
	ts := strconv.FormatInt(now.UnixMilli(), 10)
	u := b.endpoint
	query := u.Query()
	query.Set("timestamp", ts)
	query.Set("sign", sign(b.secret, ts+"\n"+b.secret))
	u.RawQuery = query.Encode()
	body, _ := json.Marshal(payload)
	return u.String(), body
}

func response(vendor string, raw []byte) error {
	var result struct {
		Code    json.RawMessage `json:"code"`
		ErrCode json.RawMessage `json:"errcode"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return errors.New("notification_invalid_response")
	}
	value := string(result.Code)
	if vendor == "dingtalk" {
		value = string(result.ErrCode)
		// DingTalk documents a numeric field and shows a string in its response example.
		if len(value) > 0 && value[0] == '"' {
			if err := json.Unmarshal(result.ErrCode, &value); err != nil {
				return errors.New("notification_invalid_response")
			}
		}
	}
	code, err := strconv.Atoi(value)
	switch {
	case err != nil:
		return errors.New("notification_invalid_response")
	case code == 0:
		return nil
	case vendor == "feishu" && code == 11232, vendor == "dingtalk" && (code == 410100 || code == 45009):
		return errors.New("notification_rate_limited")
	default:
		return errors.New("notification_rejected")
	}
}

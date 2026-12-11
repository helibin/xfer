package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

func New(cfg *config.Config, backend model.Backend, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	mux := http.NewServeMux()
	registry := prometheus.NewRegistry()
	events := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "registry_sync_webhook_events_total", Help: "Webhook requests by configured source and outcome."}, []string{"source", "outcome"})
	registry.MustRegister(events, prometheus.NewGoCollector(), prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))
	if collector, ok := backend.(prometheus.Collector); ok {
		registry.MustRegister(collector)
	}
	metricsToken := tokenFromEnv(cfg.HTTP.MetricsTokenEnv)
	sources := make(map[string]struct {
		spec  config.Provider
		token bearerToken
	}, len(cfg.Sources))
	for _, spec := range cfg.Sources {
		for _, provider := range spec.EventProviders() {
			sources[provider.Type+"/"+spec.ID] = struct {
				spec  config.Provider
				token bearerToken
			}{provider, tokenFromEnv(provider.WebhookTokenEnv)}
		}
	}
	webhook := func(w http.ResponseWriter, r *http.Request, sourceType string) {
		id := r.PathValue("sourceID")
		source, ok := sources[sourceType+"/"+id]
		if !ok {
			events.WithLabelValues("unknown", "not_found").Inc()
			logger.Warn("webhook_received", "source", "unknown", "provider", sourceType, "status", "unknown_source", "http_status", 404)
			reply(w, 404, "unknown_source")
			return
		}
		attrs := []any{"source", id, "provider", sourceType}
		respond := func(code int, status string) {
			events.WithLabelValues(id, status).Inc()
			level := slog.LevelInfo
			if code >= 500 {
				level = slog.LevelError
			} else if code >= 400 {
				level = slog.LevelWarn
			}
			logger.Log(r.Context(), level, "webhook_received", append(attrs, "status", status, "http_status", code)...)
			reply(w, code, status)
		}
		authorizedRequest := authorized(r, source.token)
		if sourceType == config.SourceHarbor {
			authorizedRequest = authorizedRequest || authorizedRawToken(r, source.token)
		}
		if !authorizedRequest {
			attrs = append(attrs, "reason", "invalid_webhook_token")
			respond(401, "unauthorized")
			return
		}
		if r.ContentLength > cfg.HTTP.MaxBodyBytes {
			respond(413, "body_too_large")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cfg.HTTP.MaxBodyBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				respond(413, "body_too_large")
			} else {
				respond(400, "invalid_event")
			}
			return
		}
		var incoming []model.Event
		var ignored bool
		if sourceType == config.SourceHarbor {
			incoming, ignored, err = decodeHarbor(r, body, id)
		} else {
			var event model.Event
			event, ignored, err = decodeEvent(r, body, config.Source{Registry: config.Registry{ID: id}, EventSource: source.spec.EventSource, EventTypePrefix: source.spec.EventTypePrefix})
			if err == nil && event.Source != source.spec.EventSource {
				attrs = append(attrs, "reason", "event_source_mismatch")
				respond(401, "unauthorized")
				return
			}
			incoming = []model.Event{event}
		}
		if err != nil {
			respond(400, "invalid_event")
			return
		}
		if len(incoming) > 0 && incoming[0].Repository != "" {
			attrs = append(attrs, "repository", incoming[0].Repository, "reference", incoming[0].Reference)
		}
		if ignored {
			respond(200, "ignored")
			return
		}
		var conflict, unavailable, accepted bool
		for _, event := range incoming {
			duplicate, err := backend.Submit(r.Context(), event)
			switch {
			case errors.Is(err, model.ErrConflict):
				conflict = true
			case err != nil:
				unavailable = true
			case !duplicate:
				accepted = true
			}
		}
		switch {
		case conflict:
			respond(409, "event_conflict")
		case unavailable:
			respond(503, "storage_unavailable")
		case accepted:
			respond(202, "accepted")
		default:
			respond(200, "duplicate")
		}
	}
	for _, sourceType := range []string{config.SourceZot, config.SourceHarbor} {
		mux.HandleFunc("POST /v1/events/"+sourceType+"/{sourceID}", func(w http.ResponseWriter, r *http.Request) {
			webhook(w, r, sourceType)
		})
	}
	// Scoped API clients remain usable when the administration principal is disabled.
	if cfg.HTTP.AdminTokenEnv != "" || len(cfg.HTTP.APIClients) > 0 {
		registerBatchAPI(mux, cfg.HTTP, backend, logger)
	}
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, "live") })
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := backend.Ready(ctx); err != nil {
			reply(w, 503, "not_ready")
			return
		}
		reply(w, 200, "ready")
	})
	metrics := promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
	if cfg.HTTP.MetricsTokenEnv != "" {
		mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
			if !authorized(r, metricsToken) {
				reply(w, 401, "unauthorized")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			metrics.ServeHTTP(w, r)
		})
	}
	return mux
}

type bearerToken struct {
	digest  [sha256.Size]byte
	enabled bool
}

func tokenFromEnv(env string) bearerToken {
	value := os.Getenv(env)
	return bearerToken{digest: sha256.Sum256([]byte(value)), enabled: value != ""}
}

func requestToken(r *http.Request) [sha256.Size]byte {
	values := r.Header.Values("Authorization")
	if len(values) == 1 {
		scheme, token, ok := strings.Cut(values[0], " ")
		if ok && strings.EqualFold(scheme, "Bearer") && token != "" && !strings.ContainsAny(token, ", \t\r\n") {
			return sha256.Sum256([]byte(token))
		}
	}
	return [sha256.Size]byte{}
}

func (expected bearerToken) matches(got [sha256.Size]byte) bool {
	return expected.enabled && subtle.ConstantTimeCompare(got[:], expected.digest[:]) == 1
}

func authorizedRawToken(r *http.Request, expected bearerToken) bool {
	values := r.Header.Values("Authorization")
	return len(values) == 1 && expected.matches(sha256.Sum256([]byte(values[0])))
}

func authorized(r *http.Request, expected bearerToken) bool {
	return expected.matches(requestToken(r))
}

func reply(w http.ResponseWriter, code int, status string) {
	if code == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	writeJSON(w, code, struct {
		Status string `json:"status"`
	}{status})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

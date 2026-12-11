package httpapi

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

type apiClient struct {
	id    string
	token bearerToken
	read  bool
	retry bool
}

type batchResponse struct {
	code     int
	status   string
	body     any
	newBatch int64
}

func registerBatchAPI(mux *http.ServeMux, cfg config.HTTP, backend model.Backend, logger *slog.Logger) {
	var clients []apiClient
	if cfg.AdminTokenEnv != "" {
		clients = append(clients, apiClient{id: "admin", token: tokenFromEnv(cfg.AdminTokenEnv), read: true, retry: true})
	}
	for _, client := range cfg.APIClients {
		clients = append(clients, apiClient{
			id: client.ID, token: tokenFromEnv(client.TokenEnv),
			read: slices.Contains(client.Permissions, config.TasksRead), retry: slices.Contains(client.Permissions, config.TasksRetry),
		})
	}
	handle := func(pattern, action, permission string, withID bool, run func(*http.Request, int64) batchResponse) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			requestID := rand.Text()
			w.Header().Set("X-Request-ID", requestID)
			w.Header().Set("Cache-Control", "no-store")
			attrs := []any{"action", action, "request_id", requestID}
			respond := func(out batchResponse) {
				if out.newBatch > 0 {
					attrs = append(attrs, "new_batch_id", out.newBatch)
				}
				logger.InfoContext(r.Context(), "api_request", append(attrs, "status", out.status, "http_status", out.code)...)
				if out.code == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "5")
				}
				if out.body != nil {
					writeJSON(w, out.code, out.body)
				} else {
					reply(w, out.code, out.status)
				}
			}
			var client apiClient
			token := requestToken(r)
			for _, candidate := range clients {
				if candidate.token.matches(token) {
					client = candidate
				}
			}
			if client.id == "" {
				respond(batchResponse{code: 401, status: "unauthorized"})
				return
			}
			attrs = append(attrs, "client_id", client.id)
			if (permission == config.TasksRead && !client.read) || (permission == config.TasksRetry && !client.retry) {
				respond(batchResponse{code: 403, status: "forbidden"})
				return
			}
			var id int64
			if withID {
				var err error
				id, err = strconv.ParseInt(r.PathValue("id"), 10, 64)
				if err != nil || id <= 0 {
					respond(batchResponse{code: 400, status: "invalid_batch_id"})
					return
				}
				attrs = append(attrs, "batch_id", id)
			}
			respond(run(r, id))
		})
	}
	handle("GET /v1/batches", "list_batches", config.TasksRead, false, func(r *http.Request, _ int64) batchResponse {
		filter, ok := parseBatchFilter(r.URL.RawQuery)
		if !ok {
			return batchResponse{code: 400, status: "invalid_query"}
		}
		page, err := backend.Batches(r.Context(), filter)
		if err != nil {
			return batchResponse{code: 503, status: "storage_unavailable"}
		}
		if page.Items == nil {
			page.Items = []model.Batch{}
		}
		for i := range page.Items {
			normalizeTasks(&page.Items[i])
		}
		return batchResponse{code: 200, status: "ok", body: page}
	})
	handle("GET /v1/batches/{id}", "get_batch", config.TasksRead, true, func(r *http.Request, id int64) batchResponse {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			return batchResponse{code: 400, status: "invalid_query"}
		}
		batch, err := backend.Batch(r.Context(), id)
		if errors.Is(err, model.ErrNotFound) {
			return batchResponse{code: 404, status: "not_found"}
		}
		if err != nil {
			return batchResponse{code: 503, status: "storage_unavailable"}
		}
		normalizeTasks(&batch)
		return batchResponse{code: 200, status: "ok", body: batch}
	})
	handle("POST /v1/batches/{id}/retry", "retry_batch", config.TasksRetry, true, func(r *http.Request, id int64) batchResponse {
		if r.URL.RawQuery != "" || r.URL.ForceQuery || !emptyBody(r) {
			return batchResponse{code: 400, status: "invalid_request"}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		result, err := backend.RetryBatch(ctx, id)
		if err != nil {
			return batchFailure(err)
		}
		body := struct {
			BatchID int64 `json:"batch_id"`
			Created bool  `json:"created"`
		}{BatchID: result.Batch.ID, Created: result.Created}
		if result.Created {
			return batchResponse{code: 202, status: "accepted", body: body, newBatch: body.BatchID}
		}
		return batchResponse{code: 200, status: "replayed", body: body, newBatch: body.BatchID}
	})
}

func emptyBody(r *http.Request) bool {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return false
	}
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	var one [1]byte
	_, err := io.ReadFull(r.Body, one[:])
	return err == io.EOF
}

func normalizeTasks(batch *model.Batch) {
	if batch.Tasks == nil {
		batch.Tasks = []model.Task{}
	}
}

func batchFailure(err error) batchResponse {
	switch {
	case errors.Is(err, model.ErrNotFound):
		return batchResponse{code: 404, status: "not_found"}
	case errors.Is(err, model.ErrBatchNotRetryable):
		return batchResponse{code: 409, status: "batch_not_retryable"}
	case errors.Is(err, model.ErrSourceChanged):
		return batchResponse{code: 409, status: "source_changed"}
	case errors.Is(err, model.ErrPolicyChanged):
		return batchResponse{code: 409, status: "policy_changed"}
	case errors.Is(err, model.ErrRetryTooSoon):
		return batchResponse{code: 429, status: "retry_too_soon"}
	case errors.Is(err, model.ErrSourceUnavailable):
		return batchResponse{code: 503, status: "source_unavailable"}
	default:
		return batchResponse{code: 503, status: "storage_unavailable"}
	}
}

func parseBatchFilter(raw string) (model.BatchFilter, bool) {
	filter := model.BatchFilter{Limit: 20}
	if raw != "" {
		for part := range strings.SplitSeq(raw, "&") {
			if part == "" {
				return filter, false
			}
		}
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return filter, false
	}
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" {
			return filter, false
		}
		value := entries[0]
		switch key {
		case "limit":
			limit, err := strconv.ParseUint(value, 10, 64)
			if err != nil || limit < 1 || limit > 100 {
				return filter, false
			}
			filter.Limit = int(limit)
		case "before_id":
			before, err := strconv.ParseUint(value, 10, 63)
			if err != nil || before == 0 {
				return filter, false
			}
			filter.BeforeID = int64(before)
		case "source", "target":
			if !config.ValidID(value) {
				return filter, false
			}
			if key == "source" {
				filter.Source = value
			} else {
				filter.Target = value
			}
		case "repository":
			if !config.ValidRepository(value) {
				return filter, false
			}
			filter.Repository = value
		case "tag":
			if !config.ValidTag(value) {
				return filter, false
			}
			filter.Tag = value
		case "state":
			switch value {
			case "pending", "running", "succeeded", "partial_failed", "failed", "superseded", "canceled":
				filter.State = value
			default:
				return filter, false
			}
		default:
			return filter, false
		}
	}
	return filter, true
}

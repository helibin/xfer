package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

type harborResource struct {
	Digest string `json:"digest"`
	Tag    string `json:"tag"`
}

func decodeHarbor(r *http.Request, body []byte, sourceID string) ([]model.Event, bool, error) {
	if len(r.Header.Values("Content-Type")) != 1 {
		return nil, false, invalidEvent
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, false, invalidEvent
	}
	object, err := strictObject(body)
	if err != nil {
		return nil, false, err
	}
	event := model.Event{SourceID: sourceID, Provider: config.SourceHarbor, Source: "harbor"}
	if json.Unmarshal(object["type"], &event.Type) != nil || event.Type == "" || strings.ContainsFunc(event.Type, unicode.IsSpace) || strings.ContainsFunc(event.Type, unicode.IsControl) {
		return nil, false, invalidEvent
	}
	var data json.RawMessage
	var occurAt *int64
	switch mediaType {
	case "application/json":
		if json.Unmarshal(object["occur_at"], &occurAt) != nil || occurAt == nil {
			return nil, false, invalidEvent
		}
		data = object["event_data"]
		if event.Type != model.HarborDefaultPush {
			var envelope map[string]json.RawMessage
			if data != nil && (json.Unmarshal(data, &envelope) != nil || envelope == nil) {
				return nil, false, invalidEvent
			}
			return nil, true, nil
		}
	case structuredJSON:
		var version string
		if json.Unmarshal(object["specversion"], &version) != nil || version != "1.0" ||
			json.Unmarshal(object["id"], &event.ID) != nil || !idPattern.MatchString(event.ID) || strings.TrimSpace(event.ID) == "" || strings.ContainsFunc(event.ID, unicode.IsControl) ||
			json.Unmarshal(object["source"], &event.Source) != nil || !config.ValidEventSource(event.Source) || strings.ContainsFunc(event.Source, unicode.IsControl) {
			return nil, false, invalidEvent
		}
		if _, present := object["data_base64"]; present {
			return nil, false, invalidEvent
		}
		if event.Type != model.HarborCloudPush {
			return nil, true, nil
		}
		data = object["data"]
	default:
		return nil, false, invalidEvent
	}

	var push map[string]json.RawMessage
	if json.Unmarshal(data, &push) != nil {
		return nil, false, invalidEvent
	}
	var repository map[string]json.RawMessage
	var name, namespace, fullName string
	if json.Unmarshal(push["repository"], &repository) != nil ||
		json.Unmarshal(repository["name"], &name) != nil ||
		json.Unmarshal(repository["namespace"], &namespace) != nil ||
		json.Unmarshal(repository["repo_full_name"], &fullName) != nil ||
		namespace == "" || strings.Contains(namespace, "/") || fullName != namespace+"/"+name || !config.ValidRepository(fullName) {
		return nil, false, invalidEvent
	}
	var resources []map[string]json.RawMessage
	if json.Unmarshal(push["resources"], &resources) != nil || len(resources) == 0 {
		return nil, false, invalidEvent
	}
	normalized := make([]harborResource, len(resources))
	for i, object := range resources {
		resource := &normalized[i]
		if json.Unmarshal(object["digest"], &resource.Digest) != nil || !digestPattern.MatchString(resource.Digest) {
			return nil, false, invalidEvent
		}
		if tag, present := object["tag"]; present && (string(tag) == "null" || json.Unmarshal(tag, &resource.Tag) != nil) {
			return nil, false, invalidEvent
		}
		if resource.Tag == "" {
			resource.Tag = resource.Digest
		} else if resource.Tag != resource.Digest && !config.ValidTag(resource.Tag) {
			return nil, false, invalidEvent
		}
	}
	event.Repository = fullName
	if occurAt != nil {
		event.ID = harborHash(struct {
			Type       string
			OccurAt    int64
			Repository string
			Resources  []harborResource
		}{event.Type, *occurAt, event.Repository, normalized})
	}
	incoming := make([]model.Event, len(normalized))
	for i, resource := range normalized {
		item := event
		if len(incoming) > 1 {
			item.ID += ":" + strconv.Itoa(i)
		}
		item.Reference, item.Digest = resource.Tag, resource.Digest
		item.Hash = harborHash(struct {
			Type       string
			Repository string
			Resource   harborResource
		}{item.Type, item.Repository, resource})
		incoming[i] = item
	}
	return incoming, false, nil
}

func harborHash(value any) string {
	normalized, _ := json.Marshal(value)
	hash := sha256.Sum256(normalized)
	return hex.EncodeToString(hash[:])
}

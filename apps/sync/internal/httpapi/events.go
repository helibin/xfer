package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"registry-sync/internal/config"
	"registry-sync/internal/model"
)

var (
	invalidEvent  = errors.New("invalid_event")
	digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	idPattern     = regexp.MustCompile(`^.{1,256}$`)
)

const structuredJSON = "application/cloudevents+json"

type zotData struct {
	Name      string `json:"name"`
	Reference string `json:"reference"`
	Digest    string `json:"digest"`
	MediaType string `json:"mediaType"`
	Manifest  string `json:"manifest,omitempty"`
}

func decodeEvent(r *http.Request, body []byte, source config.Source) (model.Event, bool, error) {
	if len(r.Header.Values("Content-Type")) != 1 {
		return model.Event{}, false, invalidEvent
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (contentType != "application/json" && contentType != structuredJSON) {
		return model.Event{}, false, invalidEvent
	}
	var evt model.Event
	evt.SourceID = source.ID
	evt.Provider = config.SourceZot
	attrs := map[string]string{}
	for k, values := range r.Header {
		name, ok := strings.CutPrefix(strings.ToLower(k), "ce-")
		if !ok {
			continue
		}
		if _, exists := attrs[name]; exists || len(values) != 1 || name == "" || name == "datacontenttype" {
			return evt, false, invalidEvent
		}
		value, err := eventHeaderValue(values[0])
		if err != nil || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
			return evt, false, invalidEvent
		}
		attrs[name] = value
	}
	object, err := strictObject(body)
	if err != nil {
		return evt, false, invalidEvent
	}
	if contentType == structuredJSON {
		for k, header := range attrs {
			value, exists := object[k]
			if !exists {
				return evt, false, invalidEvent
			}
			attribute := string(value)
			if strings.HasPrefix(attribute, `"`) {
				if err := json.Unmarshal(value, &attribute); err != nil {
					return evt, false, invalidEvent
				}
			}
			if attribute != header {
				return evt, false, invalidEvent
			}
		}
		for _, k := range []string{"specversion", "id", "source", "type", "time"} {
			if k == "time" && object[k] == nil {
				continue
			}
			var v string
			if err := json.Unmarshal(object[k], &v); err != nil {
				return evt, false, invalidEvent
			}
			attrs[k] = v
		}
		if _, hasBase64 := object["data_base64"]; hasBase64 {
			return evt, false, invalidEvent
		}
		if value, ok := object["datacontenttype"]; ok {
			var ct string
			if err := json.Unmarshal(value, &ct); err != nil {
				return evt, false, invalidEvent
			}
			media, _, err := mime.ParseMediaType(ct)
			if err != nil || media != "application/json" {
				return evt, false, invalidEvent
			}
		}
		body = object["data"]
	}
	evt.ID, evt.Source, evt.Type = attrs["id"], attrs["source"], attrs["type"]
	if value, exists := attrs["time"]; exists {
		if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
			return evt, false, invalidEvent
		}
	}
	if attrs["specversion"] != "1.0" || !idPattern.MatchString(evt.ID) || strings.TrimSpace(evt.ID) == "" || strings.ContainsFunc(evt.ID, unicode.IsControl) || !config.ValidEventSource(evt.Source) || evt.Type == "" || strings.ContainsFunc(evt.Type, unicode.IsSpace) || strings.ContainsFunc(evt.Type, unicode.IsControl) {
		return evt, false, invalidEvent
	}
	// The handler checks the configured source binding before it considers any event accepted.
	if evt.Source != source.EventSource || evt.Type != source.EventTypePrefix+".image.updated" {
		return evt, true, nil
	}
	if contentType == structuredJSON {
		object = nil
		if err := json.Unmarshal(body, &object); err != nil || object == nil {
			return evt, false, invalidEvent
		}
	}
	var data zotData
	for k, dest := range map[string]*string{"name": &data.Name, "reference": &data.Reference, "digest": &data.Digest, "mediaType": &data.MediaType, "manifest": &data.Manifest} {
		if raw, exists := object[k]; exists {
			if err := json.Unmarshal(raw, dest); err != nil || bytes.Equal(raw, []byte("null")) {
				return evt, false, invalidEvent
			}
		}
	}
	if !config.ValidRepository(data.Name) || (!config.ValidTag(data.Reference) && !digestPattern.MatchString(data.Reference)) || !digestPattern.MatchString(data.Digest) || (digestPattern.MatchString(data.Reference) && data.Reference != data.Digest) || !imageMediaType(data.MediaType) {
		return evt, false, invalidEvent
	}
	evt.Repository, evt.Reference, evt.Digest = data.Name, data.Reference, data.Digest
	// Ignore actor/request and transport representation. Neither is used for synchronization.
	normalized, _ := json.Marshal(struct {
		Type string
		Data zotData
	}{evt.Type, data})
	hash := sha256.Sum256(normalized)
	evt.Hash = hex.EncodeToString(hash[:])
	return evt, false, nil
}

func eventHeaderValue(s string) (string, error) {
	if strings.HasPrefix(s, `"`) {
		if len(s) < 2 || !strings.HasSuffix(s, `"`) {
			return "", invalidEvent
		}
		s = s[1 : len(s)-1]
		var unquoted strings.Builder
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '"':
				return "", invalidEvent
			case '\\':
				i++
				if i == len(s) {
					return "", invalidEvent
				}
			}
			unquoted.WriteByte(s[i])
		}
		s = unquoted.String()
	}
	return url.PathUnescape(s)
}

func imageMediaType(media string) bool {
	switch media {
	case "application/vnd.oci.image.manifest.v1+json", "application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.v2+json", "application/vnd.docker.distribution.manifest.list.v2+json":
		return true
	}
	return false
}

func strictObject(body []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(body) {
		return nil, invalidEvent
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if err := checkJSON(d, 0); err != nil {
		return nil, invalidEvent
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, invalidEvent
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil || object == nil {
		return nil, invalidEvent
	}
	return object, nil
}

func checkJSON(d *json.Decoder, depth int) error {
	if depth > 64 {
		return invalidEvent
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token == json.Delim('{') {
		keys := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			k, ok := key.(string)
			if !ok || keys[k] {
				return invalidEvent
			}
			keys[k] = true
			if err := checkJSON(d, depth+1); err != nil {
				return err
			}
		}
	} else if token == json.Delim('[') {
		for d.More() {
			if err := checkJSON(d, depth+1); err != nil {
				return err
			}
		}
	} else {
		return nil
	}
	_, err = d.Token()
	return err
}

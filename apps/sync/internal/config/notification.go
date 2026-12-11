package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // The production image has no system timezone database.

	"go.yaml.in/yaml/v3"
)

func checkNoticeFields(root *yaml.Node) error {
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value != "CHANNELS" {
			continue
		}
		for index, ch := range root.Content[i+1].Content {
			for j := 0; j < len(ch.Content); j += 2 {
				key := ch.Content[j].Value
				if (key == "STYLE" || key == "FORMAT" || key == "LANGUAGE" || key == "TIMEZONE") && ch.Content[j+1].Value == "" {
					return invalid(fmt.Sprintf("CHANNELS[%d].%s", index, key), "must not be empty when configured")
				}
			}
		}
	}
	return nil
}

func (c *Config) validateNotice(ch *Channel, field string) error {
	for _, option := range []struct {
		name     string
		value    *string
		fallback string
		allowed  []string
	}{
		{"STYLE", &ch.Style, "standard", []string{"compact", "standard", "detailed"}},
		{"FORMAT", &ch.Format, "native", []string{"native", "text"}},
		{"LANGUAGE", &ch.Language, "zh-CN", []string{"zh-CN", "en-US"}},
	} {
		if *option.value == "" {
			*option.value = option.fallback
		}
		valid := false
		for _, value := range option.allowed {
			valid = valid || *option.value == value
		}
		if !valid {
			return invalid(field+"."+option.name, "must be one of "+strings.Join(option.allowed, ", "))
		}
	}
	if ch.Timezone == "" {
		ch.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(ch.Timezone); err != nil || ch.Timezone == "Local" {
		return invalid(field+".TIMEZONE", "must be a valid IANA timezone")
	}
	for _, links := range []struct {
		name   string
		values map[string]string
		source bool
	}{
		{"SOURCE_URLS", ch.SourceURLs, true},
		{"TARGET_URLS", ch.TargetURLs, false},
	} {
		for id, raw := range links.values {
			known := false
			if links.source {
				for _, s := range c.Sources {
					known = known || s.ID == id
				}
			} else {
				for _, t := range c.Targets {
					known = known || t.ID == id
				}
			}
			if !known {
				return invalid(field+"."+links.name, "must reference configured registry IDs")
			}
			u, err := url.Parse(raw)
			if err != nil || len(raw) > 2048 || strings.ContainsAny(raw, "\r\n\t\\#") || u.Scheme != "https" || !validEndpoint(u.Host) || u.User != nil || u.RawQuery != "" || u.ForceQuery {
				return invalid(field+"."+links.name, "must contain HTTPS links without credentials, query or fragment")
			}
			for _, segment := range strings.Split(strings.ToLower(u.Path), "/") {
				if segment == "bot" || segment == "robot" || segment == "webhook" || segment == "webhooks" {
					return invalid(field+"."+links.name, "must link to registry pages, not notification webhooks")
				}
			}
			for _, configured := range c.Channels {
				if notificationURLKey(raw) == notificationURLKey(os.Getenv(configured.WebhookEnv)) {
					return invalid(field+"."+links.name, "must not contain a configured notification webhook")
				}
			}
		}
	}
	return nil
}

func notificationURLKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "https" {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	u.RawQuery = u.Query().Encode()
	return u.String()
}

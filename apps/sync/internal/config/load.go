package config

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	envName    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	hostname   = regexp.MustCompile(`^(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	tokenValue = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
)

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, invalid("REGISTRY_SYNC_CONFIG", "configuration file does not exist")
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, invalid("REGISTRY_SYNC_CONFIG", "permission denied reading configuration file")
		}
		return nil, invalid("REGISTRY_SYNC_CONFIG", "cannot read configuration file")
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	c := Config{Reconcile: Reconcile{Enabled: true}}
	if err := d.Decode(&c); err != nil {
		var root yaml.Node
		if yaml.Unmarshal(data, &root) == nil {
			if diagnostic := yamlFieldError(&root, reflect.TypeFor[Config](), ""); diagnostic != nil {
				return nil, diagnostic
			}
		}
		return nil, invalid("", "invalid configuration YAML: check keys, types and durations")
	}
	var extra yaml.Node
	if err := d.Decode(&extra); err != io.EOF {
		return nil, invalid("", "configuration must contain one YAML document")
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil || !plainYAML(&root) {
		if diagnostic := yamlFieldError(&root, reflect.TypeFor[Config](), ""); diagnostic != nil {
			return nil, diagnostic
		}
		return nil, invalid("", "configuration requires plain YAML without aliases, merge keys or nulls")
	}
	if err := checkSourceFields(root.Content[0], c.Sources); err != nil {
		return nil, err
	}
	if err := checkNoticeFields(root.Content[0]); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Validate key presence separately so empty values cannot bypass source-specific rules.
func checkSourceFields(root *yaml.Node, sources []Source) error {
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value != "SOURCES" {
			continue
		}
		for j, source := range root.Content[i+1].Content {
			providers := false
			for k := 0; k < len(source.Content); k += 2 {
				providers = providers || source.Content[k].Value == "PROVIDERS"
			}
			for k := 0; k < len(source.Content); k += 2 {
				key := source.Content[k].Value
				field := fmt.Sprintf("SOURCES[%d].%s", j, key)
				if providers && (key == "TYPE" || key == "EVENT_SOURCE" || key == "EVENT_TYPE_PREFIX") {
					return invalid(field, "cannot combine legacy provider fields with PROVIDERS")
				}
				if key == "PROVIDERS" {
					for p, node := range source.Content[k+1].Content {
						for n := 0; n < len(node.Content); n += 2 {
							name := node.Content[n].Value
							if name == "WEBHOOK_TOKEN_ENV" && sources[j].Providers[p].WebhookTokenEnv == "" {
								return invalid(fmt.Sprintf("%s[%d].%s", field, p, name), "environment variable reference must not be empty")
							}
							if sources[j].Providers[p].Type == SourceHarbor && (name == "EVENT_SOURCE" || name == "EVENT_TYPE_PREFIX") {
								return invalid(fmt.Sprintf("%s[%d].%s", field, p, name), "not allowed for Harbor providers")
							}
						}
					}
				}
				if key == "TYPE" && sources[j].Type == "" {
					return invalid(field, "must be zot or harbor")
				}
				if sources[j].Type == SourceHarbor && (key == "EVENT_SOURCE" || key == "EVENT_TYPE_PREFIX") {
					return invalid(field, "not allowed for Harbor sources")
				}
			}
		}
	}
	return nil
}

func plainYAML(n *yaml.Node) bool {
	switch n.Tag {
	case "", "!!map", "!!seq", "!!str", "!!int", "!!bool":
	default:
		return false
	}
	if n.Kind == yaml.AliasNode {
		return false
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Tag != "!!str" {
				return false
			}
		}
	}
	for _, child := range n.Content {
		if !plainYAML(child) {
			return false
		}
	}
	return true
}

func (c *Config) validate() error {
	if c.Version != 1 {
		return invalid("CONFIG_VERSION", "must be 1")
	}
	if _, port, err := net.SplitHostPort(c.HTTP.Listen); err != nil || !validPort(port) {
		return invalid("HTTP.LISTEN", "must be a host:port address with a valid port")
	}
	if c.HTTP.MaxBodyBytes <= 0 {
		return invalid("HTTP.MAX_BODY_BYTES", "must be greater than zero")
	}
	if strings.TrimSpace(c.Storage.Path) == "" {
		return invalid("STORAGE.PATH", "required field is missing")
	}
	w := c.Workers
	for _, setting := range []struct {
		field string
		valid bool
	}{
		{"WORKERS.SYNC", w.Sync > 0},
		{"WORKERS.NOTIFY", w.Notify > 0},
		{"WORKERS.TASK_TIMEOUT", w.TaskTimeout > 0},
		{"WORKERS.MAX_ATTEMPTS", w.MaxAttempts > 0},
		{"WORKERS.RETRY_BASE", w.RetryBase > 0},
		{"RECONCILE.INTERVAL", c.Reconcile.Interval > 0},
	} {
		if !setting.valid {
			return invalid(setting.field, "must be greater than zero")
		}
	}
	if w.RetryMax < w.RetryBase {
		return invalid("WORKERS.RETRY_MAX", "must be at least WORKERS.RETRY_BASE")
	}
	tokenDigests := map[[sha256.Size]byte]string{}
	checkToken := func(field, ref, owner string) error {
		value, err := requiredSecret(field, ref)
		if err != nil {
			return err
		}
		if !tokenValue.MatchString(value) {
			return invalid(field, "environment variable must contain a valid bearer token")
		}
		digest := sha256.Sum256([]byte(value))
		if previous, exists := tokenDigests[digest]; exists && previous != owner {
			return invalid(field, "bearer token must be distinct from other configured tokens")
		}
		tokenDigests[digest] = owner
		return nil
	}
	if c.HTTP.MetricsTokenEnv != "" {
		if err := checkToken("HTTP.METRICS_TOKEN_ENV", c.HTTP.MetricsTokenEnv, "metrics"); err != nil {
			return err
		}
	}
	if c.HTTP.AdminTokenEnv != "" {
		if err := checkToken("HTTP.ADMIN_TOKEN_ENV", c.HTTP.AdminTokenEnv, "admin"); err != nil {
			return err
		}
	}
	sources, targets := map[string]string{}, map[string]string{}
	if len(c.Sources) == 0 {
		return invalid("SOURCES", "at least one source is required")
	}
	if len(c.Targets) == 0 {
		return invalid("TARGETS", "at least one target is required")
	}
	for i := range c.Sources {
		s := &c.Sources[i]
		field := fmt.Sprintf("SOURCES[%d]", i)
		if err := validateRegistry(&s.Registry, field); err != nil {
			return err
		}
		if _, ok := sources[s.ID]; ok {
			return invalid(field+".ID", "duplicate source ID")
		}
		sources[s.ID] = s.Host
		if s.Providers != nil && len(s.Providers) == 0 {
			return invalid(field+".PROVIDERS", "at least one provider is required")
		}
		providers := s.EventProviders()
		seen := map[string]bool{}
		for j := range providers {
			p := &providers[j]
			pf := field
			if s.Providers != nil {
				pf = fmt.Sprintf("%s.PROVIDERS[%d]", field, j)
			}
			if p.Type != SourceZot && p.Type != SourceHarbor {
				return invalid(pf+".TYPE", "must be zot or harbor")
			}
			if seen[p.Type] {
				return invalid(pf+".TYPE", "duplicate provider type")
			}
			seen[p.Type] = true
			if err := checkToken(pf+".WEBHOOK_TOKEN_ENV", p.WebhookTokenEnv, "source/"+s.ID); err != nil {
				return err
			}
			if p.Type == SourceHarbor {
				continue
			}
			if p.EventSource == "" {
				p.EventSource = "zotregistry.dev"
			}
			if p.EventTypePrefix == "" {
				p.EventTypePrefix = "zotregistry"
			}
			if !ValidEventSource(p.EventSource) {
				return invalid(pf+".EVENT_SOURCE", "must be a URI reference without whitespace or user information")
			}
			if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`).MatchString(p.EventTypePrefix) {
				return invalid(pf+".EVENT_TYPE_PREFIX", "invalid event type prefix")
			}
		}
		if s.Providers == nil {
			p := providers[0]
			s.Type, s.WebhookTokenEnv, s.EventSource, s.EventTypePrefix = p.Type, p.WebhookTokenEnv, p.EventSource, p.EventTypePrefix
		} else {
			s.Providers = providers
		}
	}
	clientIDs := map[string]bool{"admin": true}
	for i, client := range c.HTTP.APIClients {
		field := fmt.Sprintf("HTTP.API_CLIENTS[%d]", i)
		if !ValidID(client.ID) {
			return invalid(field+".ID", "invalid identifier")
		}
		if clientIDs[client.ID] {
			return invalid(field+".ID", "duplicate or reserved API client ID")
		}
		clientIDs[client.ID] = true
		if err := checkToken(field+".TOKEN_ENV", client.TokenEnv, "client/"+client.ID); err != nil {
			return err
		}
		if len(client.Permissions) == 0 {
			return invalid(field+".PERMISSIONS", "at least one permission is required")
		}
		permissions := map[string]bool{}
		for i, permission := range client.Permissions {
			item := fmt.Sprintf("%s.PERMISSIONS[%d]", field, i)
			if permission != TasksRead && permission != TasksRetry {
				return invalid(item, "must be tasks:read or tasks:retry")
			}
			if permissions[permission] {
				return invalid(item, "duplicate permission")
			}
			permissions[permission] = true
		}
	}
	targetHosts := map[string]bool{}
	for i := range c.Targets {
		t := &c.Targets[i]
		field := fmt.Sprintf("TARGETS[%d]", i)
		if err := validateRegistry(&t.Registry, field); err != nil {
			return err
		}
		if _, ok := targets[t.ID]; ok {
			return invalid(field+".ID", "duplicate target ID")
		}
		targets[t.ID] = t.Host
		// Endpoint aliases must not bypass destination ownership.
		if targetHosts[t.Host] {
			return invalid(field+".REGISTRY", "duplicate target registry endpoint")
		}
		targetHosts[t.Host] = true
	}
	channels := map[string]bool{}
	for i, ch := range c.Channels {
		field := fmt.Sprintf("CHANNELS[%d]", i)
		if err := c.validateNotice(&c.Channels[i], field); err != nil {
			return err
		}
		if !identifier.MatchString(ch.ID) {
			return invalid(field+".ID", "invalid identifier")
		}
		if channels[ch.ID] {
			return invalid(field+".ID", "duplicate channel ID")
		}
		if ch.Type != "feishu" && ch.Type != "dingtalk" {
			return invalid(field+".TYPE", "must be feishu or dingtalk")
		}
		value, err := requiredSecret(field+".WEBHOOK_ENV", ch.WebhookEnv)
		if err != nil {
			return err
		}
		u, err := url.Parse(value)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || !validEndpoint(u.Host) {
			return invalid(field+".WEBHOOK_ENV", "environment variable must contain a valid HTTPS webhook URL")
		}
		if ch.SigningSecretEnv == nil {
			if ch.Type != "feishu" {
				return invalid(field+".SIGNING_SECRET_ENV", "required field is missing")
			}
		} else {
			if _, err := requiredSecret(field+".SIGNING_SECRET_ENV", *ch.SigningSecretEnv); err != nil {
				return err
			}
		}
		channels[ch.ID] = true
	}
	policies := map[string]bool{}
	edges := map[string][]string{}
	for i, p := range c.Policies {
		field := fmt.Sprintf("POLICIES[%d]", i)
		if !identifier.MatchString(p.ID) {
			return invalid(field+".ID", "invalid identifier")
		}
		if policies[p.ID] {
			return invalid(field+".ID", "duplicate policy ID")
		}
		if sources[p.Source] == "" {
			return invalid(field+".SOURCE", "must reference a configured source")
		}
		if len(p.Repositories) == 0 {
			return invalid(field+".REPOSITORIES", "at least one repository is required")
		}
		if len(p.Destinations) == 0 {
			return invalid(field+".DESTINATIONS", "at least one destination is required")
		}
		policies[p.ID] = true
		for j, g := range p.Repositories {
			if !validGlob(g, true) {
				return invalid(fmt.Sprintf("%s.REPOSITORIES[%d]", field, j), "invalid repository glob")
			}
		}
		for _, tags := range []struct {
			field string
			globs []string
		}{{"TAGS_INCLUDE", p.Include}, {"TAGS_EXCLUDE", p.Exclude}} {
			for j, g := range tags.globs {
				if !validGlob(g, false) {
					return invalid(fmt.Sprintf("%s.%s[%d]", field, tags.field, j), "invalid tag glob")
				}
			}
		}
		for j, ch := range p.Notify {
			if !channels[ch] {
				return invalid(fmt.Sprintf("%s.NOTIFY[%d]", field, j), "must reference a configured channel")
			}
		}
		for j, d := range p.Destinations {
			destination := fmt.Sprintf("%s.DESTINATIONS[%d]", field, j)
			host := targets[d.Target]
			if host == "" {
				return invalid(destination+".TARGET", "must reference a configured target")
			}
			if !validPrefix(d.StripPrefix) {
				return invalid(destination+".STRIP_PREFIX", "must be empty or a repository prefix ending in /")
			}
			if !validPrefix(d.Prefix) {
				return invalid(destination+".PREFIX", "must be empty or a repository prefix ending in /")
			}
			edges[sources[p.Source]] = append(edges[sources[p.Source]], host)
		}
	}
	if hasCycle(edges) {
		return invalid("POLICIES", "source/target registry cycle")
	}
	return validateKnownMappings(c)
}

func secret(ref string) (string, bool) {
	v, ok := os.LookupEnv(ref)
	return v, ok && envName.MatchString(ref) && strings.TrimSpace(v) != ""
}

func validateRegistry(r *Registry, field string) error {
	if !identifier.MatchString(r.ID) {
		return invalid(field+".ID", "invalid identifier")
	}
	if !validEndpoint(r.Host) {
		return invalid(field+".REGISTRY", "must be a registry host with an optional port, without credentials, scheme or path")
	}
	r.Host = canonicalEndpoint(r.Host, r.PlainHTTP)
	if r.UsernameEnv != "" || r.PasswordEnv != "" {
		if _, err := requiredSecret(field+".USERNAME_ENV", r.UsernameEnv); err != nil {
			return err
		}
		if _, err := requiredSecret(field+".PASSWORD_ENV", r.PasswordEnv); err != nil {
			return err
		}
	}
	for i, host := range r.AllowedHosts {
		if !validEndpoint(host) {
			return invalid(fmt.Sprintf("%s.ALLOWED_AUTH_STORAGE_HOSTS[%d]", field, i), "invalid endpoint")
		}
		r.AllowedHosts[i] = strings.ToLower(host)
	}
	return nil
}

func validPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n <= 65535 && strconv.Itoa(n) == port
}

func validEndpoint(s string) bool {
	host, port, err := net.SplitHostPort(s)
	if err == nil {
		if !validPort(port) {
			return false
		}
	} else {
		host = s
	}
	host = strings.TrimSuffix(host, ".")
	if strings.ContainsAny(host, "[]:") {
		if err != nil {
			if !strings.HasPrefix(host, "[") || !strings.HasSuffix(host, "]") {
				return false
			}
			host = host[1 : len(host)-1]
		}
		return strings.Contains(host, ":") && net.ParseIP(host) != nil
	}
	if err == nil && strings.HasPrefix(s, "[") {
		return false
	}
	return len(host) <= 253 && hostname.MatchString(host)
}

func canonicalEndpoint(s string, plain bool) string {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		host = s
		port = ""
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		host = ip.String()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
	}
	if port == "" || (!plain && port == "443") || (plain && port == "80") {
		return host
	}
	return host + ":" + port
}

func ValidID(s string) bool { return identifier.MatchString(s) }

func ValidEventSource(s string) bool {
	u, err := url.Parse(s)
	return s != "" && err == nil && !strings.ContainsAny(s, " \t\r\n") && u.User == nil
}

func hasCycle(edges map[string][]string) bool {
	marks := map[string]int{}
	var visit func(string) bool
	visit = func(node string) bool {
		if marks[node] != 0 {
			return marks[node] == 1
		}
		marks[node] = 1
		for _, next := range edges[node] {
			if visit(next) {
				return true
			}
		}
		marks[node] = 2
		return false
	}
	for node := range edges {
		if visit(node) {
			return true
		}
	}
	return false
}

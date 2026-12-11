package config

import "time"

type Config struct {
	Version   int       `yaml:"CONFIG_VERSION"`
	HTTP      HTTP      `yaml:"HTTP"`
	Storage   Storage   `yaml:"STORAGE"`
	Workers   Workers   `yaml:"WORKERS"`
	Reconcile Reconcile `yaml:"RECONCILE"`
	Sources   []Source  `yaml:"SOURCES"`
	Targets   []Target  `yaml:"TARGETS"`
	Channels  []Channel `yaml:"CHANNELS"`
	Policies  []Policy  `yaml:"POLICIES"`
}
type HTTP struct {
	Listen          string      `yaml:"LISTEN"`
	MetricsTokenEnv string      `yaml:"METRICS_TOKEN_ENV"`
	AdminTokenEnv   string      `yaml:"ADMIN_TOKEN_ENV"`
	MaxBodyBytes    int64       `yaml:"MAX_BODY_BYTES"`
	APIClients      []APIClient `yaml:"API_CLIENTS"`
}

const (
	TasksRead  = "tasks:read"
	TasksRetry = "tasks:retry"
)

type APIClient struct {
	ID          string   `yaml:"ID"`
	TokenEnv    string   `yaml:"TOKEN_ENV"`
	Permissions []string `yaml:"PERMISSIONS"`
}
type Storage struct {
	Path string `yaml:"PATH"`
}
type Workers struct {
	Sync        int           `yaml:"SYNC"`
	Notify      int           `yaml:"NOTIFY"`
	TaskTimeout time.Duration `yaml:"TASK_TIMEOUT"`
	MaxAttempts int           `yaml:"MAX_ATTEMPTS"`
	RetryBase   time.Duration `yaml:"RETRY_BASE"`
	RetryMax    time.Duration `yaml:"RETRY_MAX"`
}
type Reconcile struct {
	Enabled  bool          `yaml:"ENABLED"`
	Interval time.Duration `yaml:"INTERVAL"`
}
type Registry struct {
	ID           string   `yaml:"ID"`
	Host         string   `yaml:"REGISTRY"`
	UsernameEnv  string   `yaml:"USERNAME_ENV"`
	PasswordEnv  string   `yaml:"PASSWORD_ENV"`
	PlainHTTP    bool     `yaml:"TEST_ONLY_HTTP"`
	CAFile       string   `yaml:"CA_FILE"`
	AllowedHosts []string `yaml:"ALLOWED_AUTH_STORAGE_HOSTS"`
}

const (
	SourceZot    = "zot"
	SourceHarbor = "harbor"
)

type Source struct {
	Registry        `yaml:",inline"`
	Providers       []Provider `yaml:"PROVIDERS"`
	Type            string     `yaml:"TYPE"`
	WebhookTokenEnv string     `yaml:"WEBHOOK_TOKEN_ENV"`
	EventSource     string     `yaml:"EVENT_SOURCE"`
	EventTypePrefix string     `yaml:"EVENT_TYPE_PREFIX"`
}
type Provider struct {
	Type            string `yaml:"TYPE"`
	WebhookTokenEnv string `yaml:"WEBHOOK_TOKEN_ENV"`
	EventSource     string `yaml:"EVENT_SOURCE"`
	EventTypePrefix string `yaml:"EVENT_TYPE_PREFIX"`
}

// EventProviders also supports callers constructing legacy configuration directly.
func (s Source) EventProviders() []Provider {
	if s.Providers != nil {
		providers := append([]Provider(nil), s.Providers...)
		for i := range providers {
			if providers[i].WebhookTokenEnv == "" {
				providers[i].WebhookTokenEnv = s.WebhookTokenEnv
			}
		}
		return providers
	}
	typ := s.Type
	if typ == "" {
		typ = SourceZot
	}
	return []Provider{{typ, s.WebhookTokenEnv, s.EventSource, s.EventTypePrefix}}
}

type Target struct {
	Registry `yaml:",inline"`
}
type Channel struct {
	ID               string            `yaml:"ID"`
	Type             string            `yaml:"TYPE"`
	WebhookEnv       string            `yaml:"WEBHOOK_ENV"`
	SigningSecretEnv *string           `yaml:"SIGNING_SECRET_ENV"`
	Style            string            `yaml:"STYLE"`
	Format           string            `yaml:"FORMAT"`
	Language         string            `yaml:"LANGUAGE"`
	Timezone         string            `yaml:"TIMEZONE"`
	SourceURLs       map[string]string `yaml:"SOURCE_URLS"`
	TargetURLs       map[string]string `yaml:"TARGET_URLS"`
}
type Policy struct {
	ID           string        `yaml:"ID"`
	Enabled      bool          `yaml:"ENABLED"`
	Source       string        `yaml:"SOURCE"`
	Repositories []string      `yaml:"REPOSITORIES"`
	Include      []string      `yaml:"TAGS_INCLUDE"`
	Exclude      []string      `yaml:"TAGS_EXCLUDE"`
	Destinations []Destination `yaml:"DESTINATIONS"`
	Notify       []string      `yaml:"NOTIFY"`
}
type Destination struct {
	Target      string `yaml:"TARGET"`
	StripPrefix string `yaml:"STRIP_PREFIX"`
	Prefix      string `yaml:"PREFIX"`
}
type Match struct {
	Target     string
	Repository string
	Channels   []string
}

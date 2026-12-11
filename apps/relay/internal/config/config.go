package config

import (
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"gopkg.in/yaml.v3"
)

type Paths struct{ Config, Data, Cache, Tasks, Tmp, Locks, Logs, Objects string }

func ResolvePaths() (Paths, error) {
	if home := os.Getenv("XFER_HOME"); home != "" {
		if !filepath.IsAbs(home) {
			return Paths{}, domain.E(domain.InvalidConfig, "XFER_HOME must be absolute")
		}
		return paths(home, home, home), nil
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, domain.E(domain.InvalidConfig, "home directory unavailable")
	}
	var cfg, data, cache string
	switch runtime.GOOS {
	case "darwin":
		cfg = filepath.Join(user, "Library", "Application Support", "xfer")
		data = cfg
		cache = filepath.Join(user, "Library", "Caches", "xfer")
	case "windows":
		appData := os.Getenv("APPDATA")
		if !filepath.IsAbs(appData) {
			appData = filepath.Join(user, "AppData", "Roaming")
		}
		localData := os.Getenv("LOCALAPPDATA")
		if !filepath.IsAbs(localData) {
			localData = filepath.Join(user, "AppData", "Local")
		}
		cfg = filepath.Join(appData, "xfer")
		data = filepath.Join(localData, "xfer")
		cache = filepath.Join(data, "cache")
	default:
		cfg = xdg("XDG_CONFIG_HOME", filepath.Join(user, ".config"), "xfer")
		data = xdg("XDG_DATA_HOME", filepath.Join(user, ".local", "share"), "xfer")
		cache = xdg("XDG_CACHE_HOME", filepath.Join(user, ".cache"), "xfer")
	}
	return paths(cfg, data, cache), nil
}

func xdg(name, fallback, leaf string) string {
	if v := os.Getenv(name); filepath.IsAbs(v) {
		return filepath.Join(v, leaf)
	}
	return filepath.Join(fallback, leaf)
}
func paths(cfg, data, cache string) Paths {
	return Paths{filepath.Join(cfg, "config.yaml"), data, cache, filepath.Join(data, "tasks"), filepath.Join(data, "tmp"), filepath.Join(data, "locks"), filepath.Join(data, "logs"), filepath.Join(data, "objects")}
}

type Profile struct {
	Storage         string `yaml:"storage" json:"storage"`
	MaxWorkingBytes int64  `yaml:"maxWorkingBytes" json:"maxWorkingBytes"`
}
type Storage struct {
	Type           string `yaml:"type" json:"type"`
	CredentialRef  string `yaml:"credentialRef,omitempty" json:"credentialRef,omitempty"`
	Bucket         string `yaml:"bucket,omitempty" json:"bucket,omitempty"`
	Prefix         string `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	DownloadOrigin string `yaml:"downloadOrigin,omitempty" json:"downloadOrigin,omitempty"`
	AccessKeyRef   string `yaml:"accessKeyRef,omitempty" json:"accessKeyRef,omitempty"`
	SecretKeyRef   string `yaml:"secretKeyRef,omitempty" json:"secretKeyRef,omitempty"`
	Address        string `yaml:"address,omitempty" json:"address,omitempty"`
	User           string `yaml:"user,omitempty" json:"user,omitempty"`
	Root           string `yaml:"root,omitempty" json:"root,omitempty"`
	IdentityFile   string `yaml:"identityFile,omitempty" json:"identityFile,omitempty"`
	KnownHosts     string `yaml:"knownHosts,omitempty" json:"knownHosts,omitempty"`
}
type Config struct {
	Version        int                `yaml:"version" json:"version"`
	CurrentProfile string             `yaml:"currentProfile" json:"currentProfile"`
	Profiles       map[string]Profile `yaml:"profiles" json:"profiles"`
	Storages       map[string]Storage `yaml:"storages" json:"storages"`
}

func Load(file, profile string) (Config, Profile, error) {
	cfg := Config{Version: 1, CurrentProfile: "default", Profiles: map[string]Profile{"default": {Storage: "local", MaxWorkingBytes: 10 << 30}}, Storages: map[string]Storage{"local": {Type: "local"}}}
	b, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, Profile{}, domain.E(domain.InvalidConfig, "cannot read config")
	}
	if err == nil {
		dec := yaml.NewDecoder(strings.NewReader(string(b)))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil {
			return Config{}, Profile{}, domain.E(domain.InvalidConfig, "invalid config YAML or unknown field")
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return Config{}, Profile{}, domain.E(domain.InvalidConfig, "config must contain one document")
		}
	}
	if cfg.Version != 1 {
		return Config{}, Profile{}, domain.E(domain.InvalidConfig, "unsupported config version")
	}
	if profile == "" {
		profile = cfg.CurrentProfile
	}
	p, ok := cfg.Profiles[profile]
	if !ok || p.Storage == "" || p.MaxWorkingBytes <= 0 {
		return Config{}, Profile{}, domain.E(domain.InvalidConfig, "invalid profile")
	}
	for _, s := range cfg.Storages {
		if !s.valid() {
			return Config{}, Profile{}, domain.E(domain.InvalidConfig, "unsupported storage or credential reference")
		}
	}
	if _, ok := cfg.Storages[p.Storage]; !ok {
		return Config{}, Profile{}, domain.E(domain.InvalidConfig, "profile storage missing")
	}
	return cfg, p, nil
}

func (s Storage) valid() bool {
	if s.Type != "sftp" && (s.Address != "" || s.User != "" || s.Root != "" || s.IdentityFile != "" || s.KnownHosts != "") {
		return false
	}
	switch s.Type {
	case "sftp":
		host, port, err := net.SplitHostPort(s.Address)
		n, portErr := strconv.Atoi(port)
		return err == nil && host != "" && !strings.ContainsAny(host, " /\\\t\r\n") && portErr == nil && n > 0 && n <= 65535 &&
			s.User != "" && !strings.ContainsAny(s.User, " /\\\t\r\n\x00") && strings.HasPrefix(s.Root, "/") && s.Root != "/" && !strings.ContainsAny(s.Root, "\x00\r\n") &&
			filepath.IsAbs(s.KnownHosts) && (s.IdentityFile == "" || filepath.IsAbs(s.IdentityFile)) &&
			s.CredentialRef == "" && s.AccessKeyRef == "" && s.SecretKeyRef == "" && s.Bucket == "" && s.Prefix == "" && s.DownloadOrigin == ""
	case "local":
		return s.Bucket == "" && s.Prefix == "" && s.DownloadOrigin == "" && s.AccessKeyRef == "" && s.SecretKeyRef == "" &&
			(s.CredentialRef == "" || ValidCredentialRef(s.CredentialRef))
	case "qiniu":
		u, err := url.Parse(s.DownloadOrigin)
		return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path == "" &&
			!strings.ContainsAny(s.DownloadOrigin, "?#") && s.Bucket != "" && strings.Trim(s.Bucket, "abcdefghijklmnopqrstuvwxyz0123456789-") == "" &&
			domain.ValidKey(s.Prefix) == nil && s.CredentialRef == "" && ValidCredentialRef(s.AccessKeyRef) && ValidCredentialRef(s.SecretKeyRef) && s.AccessKeyRef != s.SecretKeyRef
	default:
		return false
	}
}

func ValidStorage(s Storage) bool { return s.valid() }

func ValidCredentialRef(ref string) bool {
	if !strings.HasPrefix(ref, "env:") || len(ref) <= 4 {
		return false
	}
	for i, c := range ref[4:] {
		if !(c == '_' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func ResolveCredential(ref string) (string, error) {
	if !ValidCredentialRef(ref) {
		return "", domain.E(domain.InvalidConfig, "invalid credential reference")
	}
	v := os.Getenv(ref[4:])
	if v == "" {
		return "", domain.E(domain.AuthFailed, "credential environment variable is missing")
	}
	return v, nil
}

func Redacted(cfg Config) Config {
	storages := make(map[string]Storage, len(cfg.Storages))
	for name, s := range cfg.Storages {
		if s.CredentialRef != "" {
			s.CredentialRef = "[REDACTED]"
		}
		if s.AccessKeyRef != "" {
			s.AccessKeyRef = "[REDACTED]"
		}
		if s.SecretKeyRef != "" {
			s.SecretKeyRef = "[REDACTED]"
		}
		storages[name] = s
	}
	cfg.Storages = storages
	return cfg
}

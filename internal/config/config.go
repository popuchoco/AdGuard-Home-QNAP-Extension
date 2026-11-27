package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	pathpkg "path"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Listen   string        `yaml:"listen"`
	BasePath string        `yaml:"base_path"`
	Auth     Auth          `yaml:"auth"`
	Timeouts TimeoutConfig `yaml:"timeouts"`
	Cache    CacheConfig   `yaml:"cache"`
	AdGuard  AdGuard       `yaml:"adguard"`
	Kuma     Kuma          `yaml:"uptime_kuma"`
	QTS      QTS           `yaml:"qts"`
	QuRouter QuRouter      `yaml:"qurouter"`
}

type Auth struct {
	TokenFile string `yaml:"token_file"`
}
type TimeoutConfig struct {
	RequestHeader Duration `yaml:"request_header"`
}
type CacheConfig struct {
	MaxAge           Duration `yaml:"stale_max_age"`
	RefreshWait      Duration `yaml:"refresh_cooldown"`
	JitterPercent    int      `yaml:"jitter_percent"`
	MaxResponseBytes int64    `yaml:"max_response_bytes"`
}
type AdGuard struct {
	Enabled      bool     `yaml:"enabled"`
	BaseURL      string   `yaml:"base_url"`
	Username     string   `yaml:"username"`
	PasswordFile string   `yaml:"password_file"`
	StatusTTL    Duration `yaml:"status_ttl"`
	StatsTTL     Duration `yaml:"stats_ttl"`
}
type Kuma struct {
	Enabled bool     `yaml:"enabled"`
	BaseURL string   `yaml:"base_url"`
	Slug    string   `yaml:"status_page_slug"`
	TTL     Duration `yaml:"heartbeat_ttl"`
}
type QTS struct {
	Enabled      bool     `yaml:"enabled"`
	BaseURL      string   `yaml:"base_url"`
	Username     string   `yaml:"username"`
	PasswordFile string   `yaml:"password_file"`
	VerifyTLS    bool     `yaml:"verify_tls"`
	CAFile       string   `yaml:"ca_file"`
	SSH          SSH      `yaml:"ssh"`
	SystemTTL    Duration `yaml:"system_ttl"`
	StorageTTL   Duration `yaml:"storage_ttl"`
	RAIDTTL      Duration `yaml:"raid_ttl"`
}
type QuRouter struct {
	Mode          string `yaml:"mode"`
	ManagementURL string `yaml:"management_url"`
	PingMonitor   string `yaml:"ping_monitor_name"`
	WebMonitor    string `yaml:"web_monitor_name"`
	SSH           SSH    `yaml:"ssh"`
}
type SSH struct {
	Enabled        bool     `yaml:"enabled"`
	Host           string   `yaml:"host"`
	Port           int      `yaml:"port"`
	User           string   `yaml:"user"`
	IdentityFile   string   `yaml:"identity_file"`
	KnownHostsFile string   `yaml:"known_hosts_file"`
	Timeout        Duration `yaml:"timeout"`
}

type Duration time.Duration

func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	parsed, err := time.ParseDuration(node.Value)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", node.Value, err)
	}
	*d = Duration(parsed)
	return nil
}

func (d Duration) Value() time.Duration { return time.Duration(d) }

func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8787"
	}
	if c.BasePath == "" {
		c.BasePath = "/extension"
	}
	c.BasePath = "/" + strings.Trim(strings.TrimSpace(c.BasePath), "/")
	if c.BasePath == "/" || strings.Contains(c.BasePath, "..") || strings.ContainsAny(c.BasePath, "?#") {
		return Config{}, errors.New("base_path cannot be root")
	}
	c.BasePath = pathpkg.Clean(c.BasePath)
	if c.Auth.TokenFile == "" {
		return Config{}, errors.New("auth.token_file is required")
	}
	token, err := os.ReadFile(c.Auth.TokenFile)
	if err != nil {
		return Config{}, fmt.Errorf("read auth token file: %w", err)
	}
	if len(strings.TrimSpace(string(token))) < 32 {
		return Config{}, errors.New("auth token must contain at least 32 characters")
	}
	if c.Timeouts.RequestHeader <= 0 {
		c.Timeouts.RequestHeader = Duration(5 * time.Second)
	}
	if c.Cache.MaxAge <= 0 {
		c.Cache.MaxAge = Duration(30 * time.Minute)
	}
	if c.Cache.RefreshWait <= 0 {
		c.Cache.RefreshWait = Duration(15 * time.Second)
	}
	if c.Cache.JitterPercent < 0 || c.Cache.JitterPercent > 50 {
		return Config{}, errors.New("cache.jitter_percent must be between 0 and 50")
	}
	if c.Cache.MaxResponseBytes <= 0 || c.Cache.MaxResponseBytes > 8*1024*1024 {
		c.Cache.MaxResponseBytes = 1024 * 1024
	}
	if c.AdGuard.Enabled {
		if c.AdGuard.BaseURL == "" || c.AdGuard.Username == "" || c.AdGuard.PasswordFile == "" {
			return Config{}, errors.New("enabled AdGuard source requires base_url, username and password_file")
		}
		if err := validateURL("adguard.base_url", c.AdGuard.BaseURL); err != nil {
			return Config{}, err
		}
		if c.AdGuard.StatusTTL <= 0 {
			c.AdGuard.StatusTTL = Duration(15 * time.Second)
		}
		if c.AdGuard.StatsTTL <= 0 {
			c.AdGuard.StatsTTL = Duration(30 * time.Second)
		}
	}
	if c.Kuma.Enabled {
		if c.Kuma.BaseURL == "" || c.Kuma.Slug == "" {
			return Config{}, errors.New("enabled Uptime Kuma source requires base_url and status_page_slug")
		}
		if c.Kuma.TTL <= 0 {
			c.Kuma.TTL = Duration(60 * time.Second)
		}
		if err := validateURL("uptime_kuma.base_url", c.Kuma.BaseURL); err != nil {
			return Config{}, err
		}
	}
	if c.QTS.Enabled && c.QTS.BaseURL != "" && (c.QTS.Username == "" || c.QTS.PasswordFile == "") {
		return Config{}, errors.New("enabled QTS CGI source requires username and password_file")
	}
	if c.QTS.Enabled && c.QTS.BaseURL != "" {
		if err := validateURL("qts.base_url", c.QTS.BaseURL); err != nil {
			return Config{}, err
		}
	}
	if c.QTS.SystemTTL <= 0 {
		c.QTS.SystemTTL = Duration(30 * time.Second)
	}
	if c.QTS.StorageTTL <= 0 {
		c.QTS.StorageTTL = Duration(5 * time.Minute)
	}
	if c.QTS.RAIDTTL <= 0 {
		c.QTS.RAIDTTL = Duration(60 * time.Second)
	}
	if c.QuRouter.Mode == "" {
		c.QuRouter.Mode = "uptime_kuma"
	}
	if c.QuRouter.Mode != "uptime_kuma" && c.QuRouter.Mode != "uptime_kuma+ssh" && c.QuRouter.Mode != "ssh" {
		return Config{}, errors.New("qurouter.mode must be uptime_kuma, uptime_kuma+ssh, or ssh")
	}
	if strings.Contains(c.QuRouter.Mode, "ssh") && !c.QuRouter.SSH.Enabled {
		return Config{}, errors.New("qurouter.mode includes ssh but qurouter.ssh.enabled is false")
	}
	if c.QuRouter.SSH.Enabled && c.QuRouter.Mode == "uptime_kuma" {
		return Config{}, errors.New("enable qurouter.mode uptime_kuma+ssh to collect QuRouter SSH data")
	}
	if err := validateSSH("qts.ssh", c.QTS.SSH); err != nil {
		return Config{}, err
	}
	if err := validateSSH("qurouter.ssh", c.QuRouter.SSH); err != nil {
		return Config{}, err
	}
	return c, nil
}

func validateSSH(name string, s SSH) error {
	if !s.Enabled {
		return nil
	}
	if s.Host == "" || s.User == "" || s.IdentityFile == "" || s.KnownHostsFile == "" {
		return fmt.Errorf("%s requires host, user, identity_file and known_hosts_file", name)
	}
	if s.Port == 0 {
		return fmt.Errorf("%s.port must be set when SSH is enabled", name)
	}
	if s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("%s.port must be between 1 and 65535", name)
	}
	if s.Timeout <= 0 {
		return fmt.Errorf("%s.timeout must be positive when SSH is enabled", name)
	}
	if s.Timeout.Value() > time.Minute {
		return fmt.Errorf("%s.timeout cannot exceed one minute", name)
	}
	return nil
}

func validateURL(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("%s must be an http(s) URL without embedded credentials or fragment", name)
	}
	return nil
}

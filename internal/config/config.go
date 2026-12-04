package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

type Policy string

const (
	PolicySync       Policy = "sync"
	PolicyUpsertOnly Policy = "upsert-only"
	PolicyCreateOnly Policy = "create-only"
)

type Config struct {
	// Technitium DNS Server. Set TechnitiumToken, or TechnitiumUsername and
	// TechnitiumPassword.
	TechnitiumBaseURL       string `env:"TECHNITIUM_BASEURL,required"`
	TechnitiumZone          string `env:"TECHNITIUM_ZONE,required"`
	TechnitiumToken         string `env:"TECHNITIUM_TOKEN"`
	TechnitiumUsername      string `env:"TECHNITIUM_USERNAME"`
	TechnitiumPassword      string `env:"TECHNITIUM_PASSWORD"`
	TechnitiumSkipTLSVerify bool   `env:"TECHNITIUM_SKIP_TLS_VERIFY" envDefault:"false"`

	// Docker
	DockerHost string `env:"DOCKER_HOST" envDefault:"unix:///var/run/docker.sock"`

	// DNS
	DefaultTarget     string        `env:"DEFAULT_TARGET,required"`
	OwnerID           string        `env:"TXT_OWNER" envDefault:"dexd-technitium"`
	TxtPrefix         string        `env:"TXT_PREFIX" envDefault:""`
	Policy            Policy        `env:"POLICY" envDefault:"sync"`
	DefaultTTL        DefaultTTL    `env:"DEFAULT_TTL" envDefault:"auto"`
	ReconcileInterval time.Duration `env:"RECONCILE_INTERVAL" envDefault:"5m"`

	// App
	LogLevel    slog.Level `env:"-"`
	LogLevelRaw string     `env:"LOG_LEVEL" envDefault:"info"`
	LogFormat   string     `env:"LOG_FORMAT" envDefault:"text"` // "text" or "json"
	DryRun      bool       `env:"DRY_RUN" envDefault:"false"`
	MetricsAddr string     `env:"METRICS_ADDR"`
}

type DefaultTTL int

func Load() (*Config, error) {
	var cfg Config
	if err := env.Parse(&cfg); err != nil {
		return nil, err
	}

	if u, err := url.Parse(cfg.TechnitiumBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid TECHNITIUM_BASEURL %q: must be an http:// or https:// URL with a host", cfg.TechnitiumBaseURL)
	}

	cfg.TechnitiumZone = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.TechnitiumZone)), ".")
	if cfg.TechnitiumZone == "" {
		return nil, errors.New("TECHNITIUM_ZONE must not be empty")
	}

	hasToken := cfg.TechnitiumToken != ""
	hasUser := cfg.TechnitiumUsername != ""
	hasPass := cfg.TechnitiumPassword != ""
	if hasToken == (hasUser || hasPass) || hasUser != hasPass {
		return nil, errors.New("set either TECHNITIUM_TOKEN, or both TECHNITIUM_USERNAME and TECHNITIUM_PASSWORD")
	}

	if err := cfg.Policy.Validate(); err != nil {
		return nil, err
	}
	if _, ok := os.LookupEnv("METRICS_ADDR"); !ok {
		cfg.MetricsAddr = ":8080"
	}

	if cfg.ReconcileInterval <= 0 {
		return nil, fmt.Errorf("RECONCILE_INTERVAL must be positive, got %q", cfg.ReconcileInterval)
	}

	level := strings.ToLower(strings.TrimSpace(cfg.LogLevelRaw))
	switch level {
	case "debug":
		cfg.LogLevel = slog.LevelDebug
	case "warn":
		cfg.LogLevel = slog.LevelWarn
	case "error":
		cfg.LogLevel = slog.LevelError
	default:
		if level != "info" {
			return nil, fmt.Errorf("invalid LOG_LEVEL %q: must be one of %q, %q, %q, %q", level, "debug", "info", "warn", "error")
		}
		cfg.LogLevel = slog.LevelInfo
	}

	return &cfg, nil
}

// CleartextBaseURL reports whether TECHNITIUM_BASEURL uses plain http, which
// sends the Technitium credentials unencrypted.
func (c *Config) CleartextBaseURL() bool {
	u, err := url.Parse(c.TechnitiumBaseURL)
	return err == nil && u.Scheme == "http"
}

func (p *Policy) UnmarshalText(text []byte) error {
	policy := Policy(strings.ToLower(strings.TrimSpace(string(text))))
	if err := policy.Validate(); err != nil {
		return err
	}
	*p = policy
	return nil
}

func (p Policy) Validate() error {
	switch p {
	case PolicySync, PolicyUpsertOnly, PolicyCreateOnly:
		return nil
	default:
		return fmt.Errorf("invalid POLICY %q: must be one of %q, %q, %q", p, PolicySync, PolicyUpsertOnly, PolicyCreateOnly)
	}
}

func (t *DefaultTTL) UnmarshalText(text []byte) error {
	raw := strings.ToLower(strings.TrimSpace(string(text)))
	if raw == "" || raw == "auto" {
		*t = 0
		return nil
	}

	ttl, err := strconv.Atoi(raw)
	if err != nil || ttl <= 0 {
		return fmt.Errorf("invalid DEFAULT_TTL %q: must be %q or a positive integer", string(text), "auto")
	}
	*t = DefaultTTL(ttl)
	return nil
}

func (t DefaultTTL) String() string {
	if t == 0 {
		return "auto"
	}
	return strconv.Itoa(int(t))
}

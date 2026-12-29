// Package config loads TradePilot's local configuration and environment overrides.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/goccy/go-yaml"
)

const DefaultPath = "config.yaml"

type Config struct {
	Server struct {
		Address string `yaml:"address"`
		GinMode string `yaml:"gin_mode"`
	} `yaml:"server"`
	Database struct {
		URL string `yaml:"url"`
	} `yaml:"database"`
	Redis struct {
		URL string `yaml:"url"`
	} `yaml:"redis"`
	Import struct {
		Workers           int  `yaml:"workers"`
		RedisReservations bool `yaml:"redis_reservations"`
	} `yaml:"import"`
	Shipment struct {
		ReminderAfter    time.Duration `yaml:"reminder_after"`
		ReminderInterval time.Duration `yaml:"reminder_interval"`
	} `yaml:"shipment"`
	Agent struct {
		URL    string `yaml:"url"`
		Model  string `yaml:"model"`
		APIKey string `yaml:"api_key"`
	} `yaml:"agent"`
	Bootstrap struct {
		DemoPassword          string `yaml:"demo_password"`
		PlatformAdminEmail    string `yaml:"platform_admin_email"`
		PlatformAdminPassword string `yaml:"platform_admin_password"`
	} `yaml:"bootstrap"`
}

// Load reads config.yaml from the working directory. TRADEPILOT_CONFIG can
// select a different file; that file must exist. Existing non-empty environment
// variables override YAML values, keeping environment-only deployments working.
func Load() (Config, error) {
	path := os.Getenv("TRADEPILOT_CONFIG")
	required := path != ""
	if !required {
		path = DefaultPath
	}
	return load(path, required, os.Getenv)
}

func defaults() Config {
	var cfg Config
	cfg.Server.Address = "127.0.0.1:8080"
	cfg.Server.GinMode = "release"
	cfg.Import.Workers = 4
	cfg.Shipment.ReminderAfter = 24 * time.Hour
	cfg.Shipment.ReminderInterval = 15 * time.Second
	return cfg
}

func load(path string, required bool, getenv func(string) string) (Config, error) {
	cfg := defaults()
	data, err := os.ReadFile(path)
	if err != nil {
		if required || !errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("read config %q: %w", path, err)
		}
	} else if err := yaml.UnmarshalWithOptions(data, &cfg, yaml.Strict()); err != nil {
		// The parser's error may include source lines containing credentials.
		return Config{}, fmt.Errorf("invalid YAML configuration in %q: check syntax, field names, and value types", path)
	}
	if err := cfg.applyEnvironment(getenv); err != nil {
		return Config{}, err
	}
	if cfg.Database.URL == "" {
		return Config{}, errors.New("DATABASE_URL is required: set database.url in config.yaml or the DATABASE_URL environment variable")
	}
	return cfg, nil
}

func (cfg *Config) applyEnvironment(getenv func(string) string) error {
	for _, item := range []struct {
		name  string
		field *string
	}{
		{"DATABASE_URL", &cfg.Database.URL},
		{"REDIS_URL", &cfg.Redis.URL},
		{"HTTP_ADDR", &cfg.Server.Address},
		{"GIN_MODE", &cfg.Server.GinMode},
		{"AGENT_URL", &cfg.Agent.URL},
		{"AGENT_MODEL", &cfg.Agent.Model},
		{"AGENT_API_KEY", &cfg.Agent.APIKey},
		{"DEMO_PASSWORD", &cfg.Bootstrap.DemoPassword},
		{"PLATFORM_ADMIN_EMAIL", &cfg.Bootstrap.PlatformAdminEmail},
		{"PLATFORM_ADMIN_PASSWORD", &cfg.Bootstrap.PlatformAdminPassword},
	} {
		if value := getenv(item.name); value != "" {
			*item.field = value
		}
	}
	if value := getenv("IMPORT_WORKERS"); value != "" {
		workers, err := strconv.Atoi(value)
		if err != nil {
			return errors.New("IMPORT_WORKERS must be an integer between 1 and 16")
		}
		cfg.Import.Workers = workers
	}
	if value := getenv("IMPORT_REDIS_RESERVATIONS"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errors.New("IMPORT_REDIS_RESERVATIONS must be true or false")
		}
		cfg.Import.RedisReservations = enabled
	}
	for _, item := range []struct {
		name  string
		field *time.Duration
	}{
		{"SHIPMENT_REMINDER_AFTER", &cfg.Shipment.ReminderAfter},
		{"SHIPMENT_REMINDER_INTERVAL", &cfg.Shipment.ReminderInterval},
	} {
		if value := getenv(item.name); value != "" {
			duration, err := time.ParseDuration(value)
			if err != nil {
				return fmt.Errorf("%s must be a duration of at least 1s", item.name)
			}
			*item.field = duration
		}
	}
	return nil
}

// ValidateServer checks the settings that are only used when serving requests.
func (cfg Config) ValidateServer() error {
	if cfg.Server.Address == "" {
		return errors.New("server.address (HTTP_ADDR) must not be empty")
	}
	switch cfg.Server.GinMode {
	case "debug", "release", "test":
	default:
		return errors.New("server.gin_mode (GIN_MODE) must be debug, release, or test")
	}
	if cfg.Import.Workers < 1 || cfg.Import.Workers > 16 {
		return errors.New("import.workers (IMPORT_WORKERS) must be between 1 and 16")
	}
	if cfg.Import.RedisReservations && cfg.Redis.URL == "" {
		return errors.New("import.redis_reservations (IMPORT_REDIS_RESERVATIONS) requires redis.url (REDIS_URL)")
	}
	if cfg.Shipment.ReminderAfter < time.Second {
		return errors.New("shipment.reminder_after (SHIPMENT_REMINDER_AFTER) must be a duration of at least 1s")
	}
	if cfg.Shipment.ReminderInterval < time.Second {
		return errors.New("shipment.reminder_interval (SHIPMENT_REMINDER_INTERVAL) must be a duration of at least 1s")
	}
	return nil
}

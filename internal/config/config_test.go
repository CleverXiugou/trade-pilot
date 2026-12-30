package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func noEnv(string) string { return "" }

func configFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExampleConfiguration(t *testing.T) {
	cfg, err := load(filepath.Join("..", "..", "config.example.yaml"), true, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatal(err)
	}
	if cfg.Database.URL != "postgres://tradepilot:tradepilot@127.0.0.1:55440/tradepilot?sslmode=disable" ||
		cfg.Redis.URL != "redis://127.0.0.1:56380/0" ||
		cfg.Server.Address != "127.0.0.1:8080" || cfg.Server.GinMode != "release" ||
		cfg.Import.Workers != 4 || cfg.Import.RedisReservations ||
		cfg.Shipment.ReminderAfter != 24*time.Hour || cfg.Shipment.ReminderInterval != 15*time.Second {
		t.Fatal("example configuration does not match local development defaults")
	}
	if cfg.Agent.APIKey != "" || cfg.Bootstrap.DemoPassword != "" || cfg.Bootstrap.PlatformAdminPassword != "" {
		t.Fatal("example must not contain secrets")
	}
}

func TestPartialConfigurationKeepsDefaults(t *testing.T) {
	path := configFile(t, `database:
  url: postgres://local
server:
  address: 127.0.0.1:9090
shipment:
  reminder_after: 30s
`)
	cfg, err := load(path, true, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Address != "127.0.0.1:9090" || cfg.Shipment.ReminderAfter != 30*time.Second {
		t.Fatal("YAML values were not loaded")
	}
	if cfg.Server.GinMode != "release" || cfg.Import.Workers != 4 || cfg.Shipment.ReminderInterval != 15*time.Second {
		t.Fatal("default values were not preserved")
	}
}

func TestEnvironmentOverridesYaml(t *testing.T) {
	path := configFile(t, `database:
  url: postgres://file
redis:
  url: redis://file
import:
  workers: 2
  redis_reservations: true
shipment:
  reminder_after: 1h
  reminder_interval: 10s
agent:
  url: https://file.example
  model: file-model
  api_key: file-key
bootstrap:
  demo_password: file-demo
  platform_admin_email: file@example.com
  platform_admin_password: file-password
`)
	env := map[string]string{
		"DATABASE_URL": "postgres://environment", "REDIS_URL": "redis://environment",
		"HTTP_ADDR": "127.0.0.1:9000", "GIN_MODE": "debug", "IMPORT_WORKERS": "8",
		"IMPORT_REDIS_RESERVATIONS": "false", "SHIPMENT_REMINDER_AFTER": "2h",
		"SHIPMENT_REMINDER_INTERVAL": "2s", "AGENT_URL": "https://env.example",
		"AGENT_MODEL": "env-model", "AGENT_API_KEY": "env-key", "DEMO_PASSWORD": "env-demo",
		"PLATFORM_ADMIN_EMAIL": "env@example.com", "PLATFORM_ADMIN_PASSWORD": "env-password",
	}
	cfg, err := load(path, true, func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatal(err)
	}
	if cfg.Database.URL != env["DATABASE_URL"] || cfg.Redis.URL != env["REDIS_URL"] ||
		cfg.Server.Address != env["HTTP_ADDR"] || cfg.Server.GinMode != "debug" ||
		cfg.Import.Workers != 8 || cfg.Import.RedisReservations ||
		cfg.Shipment.ReminderAfter != 2*time.Hour || cfg.Shipment.ReminderInterval != 2*time.Second ||
		cfg.Agent.URL != env["AGENT_URL"] || cfg.Agent.Model != env["AGENT_MODEL"] || cfg.Agent.APIKey != env["AGENT_API_KEY"] ||
		cfg.Bootstrap.DemoPassword != env["DEMO_PASSWORD"] || cfg.Bootstrap.PlatformAdminEmail != env["PLATFORM_ADMIN_EMAIL"] ||
		cfg.Bootstrap.PlatformAdminPassword != env["PLATFORM_ADMIN_PASSWORD"] {
		t.Fatal("environment values did not override YAML")
	}
}

func TestMissingFileAndDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	env := func(name string) string {
		if name == "DATABASE_URL" {
			return "postgres://environment"
		}
		return ""
	}
	if cfg, err := load(path, false, env); err != nil || cfg.Database.URL != "postgres://environment" {
		t.Fatal("environment-only startup should work when the default file is absent")
	}
	if _, err := load(path, true, env); err == nil || !strings.Contains(err.Error(), "read config") {
		t.Fatal("an explicitly selected missing file must be rejected")
	}
	if _, err := load(path, false, noEnv); err == nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
		t.Fatal("missing database configuration must be rejected")
	}
}

func TestLoadSelectedFile(t *testing.T) {
	path := configFile(t, "database:\n  url: postgres://selected\n")
	t.Setenv("TRADEPILOT_CONFIG", path)
	for _, name := range []string{"DATABASE_URL", "IMPORT_WORKERS", "IMPORT_REDIS_RESERVATIONS", "SHIPMENT_REMINDER_AFTER", "SHIPMENT_REMINDER_INTERVAL"} {
		t.Setenv(name, "")
	}
	cfg, err := Load()
	if err != nil || cfg.Database.URL != "postgres://selected" {
		t.Fatal("TRADEPILOT_CONFIG was not honored")
	}
}

func TestInvalidYamlDoesNotExposeSecrets(t *testing.T) {
	for _, content := range []string{
		"database:\n  url: postgres://secret-value\n  typo: true\n",
		"agent:\n  api_key: [secret-value\n",
		"database:\n  url: postgres://secret-value\nimport:\n  workers: invalid\n",
		"database:\n  url: postgres://secret-value\nshipment:\n  reminder_after: invalid\n",
	} {
		_, err := load(configFile(t, content), true, noEnv)
		if err == nil || !strings.Contains(err.Error(), "invalid YAML") || strings.Contains(err.Error(), "secret-value") {
			t.Fatal("invalid YAML should be rejected without leaking credentials")
		}
	}
}

func TestServerValidation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		modify   func(*Config)
		expected string
	}{
		{"address", func(c *Config) { c.Server.Address = "" }, "HTTP_ADDR"},
		{"gin mode", func(c *Config) { c.Server.GinMode = "other" }, "GIN_MODE"},
		{"low workers", func(c *Config) { c.Import.Workers = 0 }, "IMPORT_WORKERS"},
		{"high workers", func(c *Config) { c.Import.Workers = 17 }, "IMPORT_WORKERS"},
		{"missing redis", func(c *Config) { c.Import.RedisReservations = true }, "REDIS_URL"},
		{"reminder after", func(c *Config) { c.Shipment.ReminderAfter = 0 }, "SHIPMENT_REMINDER_AFTER"},
		{"reminder interval", func(c *Config) { c.Shipment.ReminderInterval = time.Millisecond }, "SHIPMENT_REMINDER_INTERVAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaults()
			tc.modify(&cfg)
			if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), tc.expected) {
				t.Fatalf("expected validation error for %s, got %v", tc.expected, err)
			}
		})
	}
}

func TestInvalidEnvironmentValues(t *testing.T) {
	for _, name := range []string{"IMPORT_WORKERS", "IMPORT_REDIS_RESERVATIONS", "SHIPMENT_REMINDER_AFTER", "SHIPMENT_REMINDER_INTERVAL"} {
		t.Run(name, func(t *testing.T) {
			cfg := defaults()
			err := cfg.applyEnvironment(func(key string) string {
				if key == name {
					return "invalid"
				}
				return ""
			})
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("expected error for %s, got %v", name, err)
			}
		})
	}
}

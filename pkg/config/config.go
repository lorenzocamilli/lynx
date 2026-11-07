package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/mitchellh/go-homedir"
	"gopkg.in/yaml.v2"
)

const DefaultPath = "~/.lynx/config.yaml"

const DefaultMaxBodyBytes = 10 * 1024 * 1024 // 10 MB

const DefaultLogLevel = "info"

type Config struct {
	Host         string `yaml:"host" json:"host"`
	Port         int    `yaml:"port" json:"port"`
	MaxBodyBytes int64  `yaml:"maxBodyBytes" json:"maxBodyBytes"`
	LogLevel     string `yaml:"logLevel" json:"logLevel"`
	// RedactHeaders lists header names whose values are masked before a request
	// or response is stored in the log. Empty (default) disables redaction —
	// captured traffic is stored verbatim, which is what most pentest workflows
	// want. Matching is case-insensitive, e.g. ["Authorization", "Cookie"].
	RedactHeaders []string `yaml:"redactHeaders" json:"redactHeaders"`
}

func Default() Config {
	return Config{
		Host:         "127.0.0.1",
		Port:         8080,
		MaxBodyBytes: DefaultMaxBodyBytes,
		LogLevel:     DefaultLogLevel,
	}
}

// Validate checks settings shared by startup, persistence and the admin API.
// Missing YAML fields inherit Default; invalid settings are rejected, not repaired.
func (cfg Config) Validate() error {
	if net.ParseIP(cfg.Host) == nil && !validHostname(cfg.Host) {
		return fmt.Errorf("host must be a nonempty hostname or unbracketed IP address")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if cfg.MaxBodyBytes <= 0 {
		return fmt.Errorf("maxBodyBytes must be greater than zero")
	}
	switch cfg.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("logLevel must be one of: debug, info, warn, error")
	}
	for _, name := range cfg.RedactHeaders {
		if name == "" || strings.IndexFunc(name, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("!#$%&'*+-.^_`|~", r)
		}) != -1 {
			return fmt.Errorf("redactHeaders must contain valid HTTP header names")
		}
	}
	return nil
}

// Hostnames are checked syntactically only; resolution belongs to server startup.
func validHostname(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// Load reads config from path. Returns defaults if the file doesn't exist yet.
func Load(path string) (Config, error) {
	cfg := Default()

	expandedPath, err := homedir.Expand(path)
	if err != nil {
		return cfg, fmt.Errorf("config: failed to expand path: %w", err)
	}

	data, err := os.ReadFile(expandedPath)
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("config: failed to read file: %w", err)
	}

	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return cfg, fmt.Errorf("config: failed to parse file: %w", err)
	}

	if err := cfg.Validate(); err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	return cfg, nil
}

// Save writes config to path, creating parent directories as needed.
func Save(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	expandedPath, err := homedir.Expand(path)
	if err != nil {
		return fmt.Errorf("config: failed to expand path: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(expandedPath), 0o700); err != nil {
		return fmt.Errorf("config: failed to create directory: %w", err)
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("config: failed to marshal config: %w", err)
	}

	if err := os.WriteFile(expandedPath, data, 0o600); err != nil {
		return fmt.Errorf("config: failed to write file: %w", err)
	}

	return nil
}

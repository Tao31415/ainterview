package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/Tao31415/ainterview/core/internal/interview"
)

// Config is the root configuration loaded from a single YAML file.
type Config struct {
	LLM       LLMConfig            `yaml:"llm" json:"llm"`
	Interview interview.Constraint `yaml:"interview" json:"interview"`
}

// LLMConfig configures the OpenAI-compatible LLM provider.
type LLMConfig struct {
	Provider string `yaml:"provider" json:"provider"`
	BaseURL  string `yaml:"base_url" json:"base_url"`
	Model    string `yaml:"model" json:"model"`
	APIKey   string `yaml:"api_key" json:"api_key"`
}

// Load reads the configuration from the given path and applies environment
// variable overrides for sensitive values (api key).
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	applyEnvOverrides(&cfg)
	return &cfg, nil
}

// applyEnvOverrides lets environment variables override sensitive config values.
func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("LLM_API_KEY"); v != "" {
		cfg.LLM.APIKey = v
	}
	if v := os.Getenv("LLM_BASE_URL"); v != "" {
		cfg.LLM.BaseURL = v
	}
	if v := os.Getenv("LLM_MODEL"); v != "" {
		cfg.LLM.Model = v
	}
}

// Default returns a configuration built from environment variable overrides
// alone, used when no config file is present.
func Default() *Config {
	cfg := &Config{}
	applyEnvOverrides(cfg)
	return cfg
}

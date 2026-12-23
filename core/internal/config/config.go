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
	ASR       ASRConfig            `yaml:"asr" json:"asr"`
	TTS       TTSConfig            `yaml:"tts" json:"tts"`
	VAD       VADConfig            `yaml:"vad" json:"vad"`
}

// LLMConfig configures the OpenAI-compatible LLM provider.
type LLMConfig struct {
	Provider string `yaml:"provider" json:"provider"`
	BaseURL  string `yaml:"base_url" json:"base_url"`
	Model    string `yaml:"model" json:"model"`
	APIKey   string `yaml:"api_key" json:"api_key"`
}

// ASRConfig configures the OpenAI-compatible ASR (speech-to-text) provider.
type ASRConfig struct {
	Provider string `yaml:"provider" json:"provider"`
	BaseURL  string `yaml:"base_url" json:"base_url"`
	Model    string `yaml:"model" json:"model"`
	APIKey   string `yaml:"api_key" json:"api_key"`
}

// TTSConfig configures the OpenAI-compatible TTS (text-to-speech) provider.
type TTSConfig struct {
	Provider   string `yaml:"provider" json:"provider"`
	BaseURL    string `yaml:"base_url" json:"base_url"`
	Model      string `yaml:"model" json:"model"`
	APIKey     string `yaml:"api_key" json:"api_key"`
	Voice      string `yaml:"voice" json:"voice"`
	Format     string `yaml:"format" json:"format"`
	SampleRate int    `yaml:"sample_rate" json:"sample_rate"`
}

// VADConfig configures the locally-embedded voice activity detector.
type VADConfig struct {
	Threshold  float64 `yaml:"threshold" json:"threshold"`
	SilenceMS  int     `yaml:"silence_ms" json:"silence_ms"`
	SampleRate int     `yaml:"sample_rate" json:"sample_rate"`
}

// Defaults for VAD when not set in config.
const (
	defaultThreshold     = 500.0
	defaultSilenceMS     = 600
	defaultSampleRate    = 16000
	defaultTTSSampleRate = 24000
)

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
	fillDefaults(&cfg)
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
	if v := os.Getenv("ASR_API_KEY"); v != "" {
		cfg.ASR.APIKey = v
	}
	if v := os.Getenv("ASR_BASE_URL"); v != "" {
		cfg.ASR.BaseURL = v
	}
	if v := os.Getenv("ASR_MODEL"); v != "" {
		cfg.ASR.Model = v
	}
	if v := os.Getenv("TTS_API_KEY"); v != "" {
		cfg.TTS.APIKey = v
	}
	if v := os.Getenv("TTS_BASE_URL"); v != "" {
		cfg.TTS.BaseURL = v
	}
	if v := os.Getenv("TTS_MODEL"); v != "" {
		cfg.TTS.Model = v
	}
}

// fillDefaults sets non-sensitive defaults for fields left unset, so the
// pipeline runs with sane values even from a minimal config file.
func fillDefaults(cfg *Config) {
	if cfg.TTS.Format == "" {
		cfg.TTS.Format = "pcm"
	}
	if cfg.TTS.SampleRate <= 0 {
		cfg.TTS.SampleRate = defaultTTSSampleRate
	}
	if cfg.VAD.Threshold == 0 {
		cfg.VAD.Threshold = defaultThreshold
	}
	if cfg.VAD.SilenceMS <= 0 {
		cfg.VAD.SilenceMS = defaultSilenceMS
	}
	if cfg.VAD.SampleRate <= 0 {
		cfg.VAD.SampleRate = defaultSampleRate
	}
}

// Default returns a configuration built from environment variable overrides
// alone, used when no config file is present.
func Default() *Config {
	cfg := &Config{}
	applyEnvOverrides(cfg)
	fillDefaults(cfg)
	return cfg
}

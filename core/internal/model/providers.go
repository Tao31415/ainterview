package model

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"

	"github.com/Tao31415/ainterview/core/internal/config"
)

// LLMFactory builds an LLM implementation for one provider name.
type LLMFactory func(config.LLMConfig) (LLM, error)

// ASRFactory builds an ASR implementation for one provider name.
type ASRFactory func(config.ASRConfig) (ASR, error)

// TTSFactory builds a TTS implementation for one provider name.
type TTSFactory func(config.TTSConfig) (TTS, error)

// ProviderRegistry maps configured provider names to protocol adapters. The
// rest of Core only consumes the unified LLM/ASR/TTS interfaces.
type ProviderRegistry struct {
	llm map[string]LLMFactory
	asr map[string]ASRFactory
	tts map[string]TTSFactory
}

// Providers holds the model clients selected from one configuration snapshot.
type Providers struct {
	LLM    LLM
	ASR    ASR
	TTS    TTS
	config *config.Config
}

// DefaultProviderRegistry returns the built-in OpenAI-compatible and native
// vendor adapters.
func DefaultProviderRegistry() *ProviderRegistry {
	openAIChat := func(cfg config.LLMConfig) (LLM, error) {
		return NewLLMClient(cfg), nil
	}
	openAISpeech := func(cfg config.ASRConfig) (ASR, error) {
		return NewASRClient(cfg), nil
	}
	openAIVoice := func(cfg config.TTSConfig) (TTS, error) {
		return NewTTSClient(cfg), nil
	}
	return &ProviderRegistry{
		llm: map[string]LLMFactory{
			"openai":            openAIChat,
			"openai-compatible": openAIChat,
			"anthropic":         NewAnthropicLLM,
		},
		asr: map[string]ASRFactory{
			"openai":            openAISpeech,
			"openai-compatible": openAISpeech,
			"deepgram":          NewDeepgramASR,
		},
		tts: map[string]TTSFactory{
			"openai":            openAIVoice,
			"openai-compatible": openAIVoice,
			"elevenlabs":        NewElevenLabsTTS,
		},
	}
}

// NewProviders builds the configured LLM, ASR and TTS clients.
func NewProviders(cfg *config.Config) (*Providers, error) {
	return DefaultProviderRegistry().Build(cfg)
}

// Build selects one adapter for each model class from cfg.
func (r *ProviderRegistry) Build(cfg *config.Config) (*Providers, error) {
	llmName := normalizeProviderName(cfg.LLM.Provider)
	llmFactory, ok := r.llm[llmName]
	if !ok {
		return nil, unsupportedProvider("llm", llmName, r.llmNames())
	}
	asrName := normalizeProviderName(cfg.ASR.Provider)
	asrFactory, ok := r.asr[asrName]
	if !ok {
		return nil, unsupportedProvider("asr", asrName, r.asrNames())
	}
	ttsName := normalizeProviderName(cfg.TTS.Provider)
	ttsFactory, ok := r.tts[ttsName]
	if !ok {
		return nil, unsupportedProvider("tts", ttsName, r.ttsNames())
	}

	llm, err := llmFactory(cfg.LLM)
	if err != nil {
		return nil, fmt.Errorf("init llm provider %q: %w", llmName, err)
	}
	asr, err := asrFactory(cfg.ASR)
	if err != nil {
		return nil, fmt.Errorf("init asr provider %q: %w", asrName, err)
	}
	tts, err := ttsFactory(cfg.TTS)
	if err != nil {
		return nil, fmt.Errorf("init tts provider %q: %w", ttsName, err)
	}
	return &Providers{LLM: llm, ASR: asr, TTS: tts, config: cfg}, nil
}

func normalizeProviderName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "openai"
	}
	return name
}

func unsupportedProvider(kind, name string, supported []string) error {
	return fmt.Errorf("unsupported %s provider %q (supported: %s)", kind, name, strings.Join(supported, ", "))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for name := range m {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	return keys
}

func (r *ProviderRegistry) llmNames() []string { return sortedKeys(r.llm) }
func (r *ProviderRegistry) asrNames() []string { return sortedKeys(r.asr) }
func (r *ProviderRegistry) ttsNames() []string { return sortedKeys(r.tts) }

// ScoringRoute binds retries to the same service without persisting its URL
// or credentials. The model name can be restored independently of a reload.
func (p *Providers) ScoringRoute() (modelName, endpoint string) {
	if p.config == nil {
		return "", ""
	}
	cfg := p.config.LLM
	route := normalizeProviderName(cfg.Provider) + "\x00" + strings.TrimRight(cfg.BaseURL, "/")
	// The native Messages adapter trims the configured name before
	// sending it. Record the same identifier in retries and reports.
	if normalizeProviderName(cfg.Provider) == "anthropic" {
		cfg.Model = strings.TrimSpace(cfg.Model)
	}
	return cfg.Model, fmt.Sprintf("%x", sha256.Sum256([]byte(route)))
}

// WithScoringModel restores a previous model on the configured endpoint. A
// rotated credential is only used with the service it was configured for.
func (p *Providers) WithScoringModel(name string) (LLM, error) {
	cfg := p.config.LLM
	cfg.Model = name
	factory := DefaultProviderRegistry().llm[normalizeProviderName(cfg.Provider)]
	if factory == nil {
		return nil, fmt.Errorf("no matching scoring provider")
	}
	return factory(cfg)
}

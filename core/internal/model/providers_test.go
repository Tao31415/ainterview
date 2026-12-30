package model

import (
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestNewProvidersSelectsAdapters(t *testing.T) {
	openAI, err := NewProviders(&config.Config{})
	if err != nil {
		t.Fatalf("default providers: %v", err)
	}
	if _, ok := openAI.LLM.(*LLMClient); !ok {
		t.Fatalf("default LLM = %T, want *LLMClient", openAI.LLM)
	}
	if _, ok := openAI.ASR.(*ASRClient); !ok {
		t.Fatalf("default ASR = %T, want *ASRClient", openAI.ASR)
	}
	if _, ok := openAI.TTS.(*TTSClient); !ok {
		t.Fatalf("default TTS = %T, want *TTSClient", openAI.TTS)
	}

	compatible, err := NewProviders(&config.Config{
		LLM: config.LLMConfig{Provider: "OpenAI-Compatible"},
	})
	if err != nil {
		t.Fatalf("openai-compatible: %v", err)
	}
	if _, ok := compatible.LLM.(*LLMClient); !ok {
		t.Fatalf("openai-compatible LLM = %T", compatible.LLM)
	}

	native, err := NewProviders(&config.Config{
		LLM: config.LLMConfig{Provider: "anthropic", Model: "claude-test"},
		ASR: config.ASRConfig{Provider: "deepgram"},
		TTS: config.TTSConfig{Provider: "elevenlabs", Voice: "voice123", Format: "pcm", SampleRate: 24000},
	})
	if err != nil {
		t.Fatalf("native providers: %v", err)
	}
	if _, ok := native.LLM.(*AnthropicClient); !ok {
		t.Fatalf("anthropic LLM = %T", native.LLM)
	}
	if _, ok := native.ASR.(*DeepgramASR); !ok {
		t.Fatalf("deepgram ASR = %T", native.ASR)
	}
	if _, ok := native.TTS.(*ElevenLabsTTS); !ok {
		t.Fatalf("elevenlabs TTS = %T", native.TTS)
	}
	if _, ok := native.TTS.(StreamingTTS); !ok {
		t.Fatal("ElevenLabs adapter must implement StreamingTTS")
	}
}

func TestNewProvidersErrors(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{name: "llm", cfg: config.Config{LLM: config.LLMConfig{Provider: "bogus"}}, want: `unsupported llm provider "bogus"`},
		{name: "asr", cfg: config.Config{ASR: config.ASRConfig{Provider: "bogus"}}, want: `unsupported asr provider "bogus"`},
		{name: "tts", cfg: config.Config{TTS: config.TTSConfig{Provider: "bogus"}}, want: `unsupported tts provider "bogus"`},
		{name: "anthropic model", cfg: config.Config{LLM: config.LLMConfig{Provider: "anthropic"}}, want: "init llm provider"},
		{name: "elevenlabs voice", cfg: config.Config{TTS: config.TTSConfig{Provider: "elevenlabs", SampleRate: 24000}}, want: "init tts provider"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewProviders(&tc.cfg)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestScoringRouteUsesSubmittedModel(t *testing.T) {
	p, err := NewProviders(&config.Config{LLM: config.LLMConfig{Provider: "anthropic", Model: "  local-evaluator "}})
	if err != nil {
		t.Fatal(err)
	}
	if name, _ := p.ScoringRoute(); name != "local-evaluator" || name != p.LLM.(*AnthropicClient).model {
		t.Fatal("report model differs from request model")
	}
}

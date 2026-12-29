package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/interview"
)

func TestLoadInterviewConstraint(t *testing.T) {
	yaml := `
llm:
  provider: openai
  base_url: https://api.openai.com/v1
  model: gpt-4o-mini
  api_key: ""
interview:
  persona: "You are a rigorous interviewer."
  rubric:
    - name: depth
      weight: 0.6
      criteria: "deep understanding"
  question_bank:
    - "Explain your hardest project."
`
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Interview.Persona != "You are a rigorous interviewer." {
		t.Fatalf("unexpected persona: %q", cfg.Interview.Persona)
	}
	if len(cfg.Interview.Rubric) != 1 || cfg.Interview.Rubric[0].Name != "depth" {
		t.Fatalf("unexpected rubric: %+v", cfg.Interview.Rubric)
	}
	if len(cfg.Interview.QuestionBank) != 1 || cfg.Interview.QuestionBank[0] != "Explain your hardest project." {
		t.Fatalf("unexpected question bank: %+v", cfg.Interview.QuestionBank)
	}
}

func TestEnvOverridesAPIKey(t *testing.T) {
	t.Setenv("LLM_API_KEY", "sk-test")
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("llm:\n  model: gpt-4o-mini\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LLM.APIKey != "sk-test" {
		t.Fatalf("expected env api key override, got %q", cfg.LLM.APIKey)
	}
}

func TestLoadAudioConfig(t *testing.T) {
	yaml := `
asr:
  provider: openai
  base_url: https://api.openai.com/v1
  model: whisper-1
  api_key: asr-key
tts:
  provider: openai
  base_url: https://api.openai.com/v1
  model: tts-1
  voice: alloy
  format: pcm
  sample_rate: 24000
vad:
  threshold: 600
  silence_ms: 800
  sample_rate: 24000
`
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ASR.Model != "whisper-1" || cfg.ASR.APIKey != "asr-key" {
		t.Fatalf("unexpected asr config: %+v", cfg.ASR)
	}
	if cfg.TTS.Voice != "alloy" || cfg.TTS.Format != "pcm" || cfg.TTS.SampleRate != 24000 {
		t.Fatalf("unexpected tts config: %+v", cfg.TTS)
	}
	if cfg.VAD.Threshold != 600 || cfg.VAD.SilenceMS != 800 || cfg.VAD.SampleRate != 24000 {
		t.Fatalf("unexpected vad config: %+v", cfg.VAD)
	}
}

func TestAudioEnvOverrides(t *testing.T) {
	t.Setenv("ASR_API_KEY", "sk-asr")
	t.Setenv("TTS_API_KEY", "sk-tts")
	t.Setenv("ASR_MODEL", "whisper-1")
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("llm:\n  model: x\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ASR.APIKey != "sk-asr" || cfg.TTS.APIKey != "sk-tts" || cfg.ASR.Model != "whisper-1" {
		t.Fatalf("unexpected env overrides: asr=%+v tts=%+v", cfg.ASR, cfg.TTS)
	}
}

func TestAudioDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("llm:\n  model: x\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.TTS.Format != "pcm" || cfg.TTS.SampleRate != 24000 || cfg.VAD.SilenceMS != 600 || cfg.VAD.SampleRate != 16000 || cfg.VAD.Threshold != 500 {
		t.Fatalf("unexpected audio defaults: tts=%+v vad=%+v", cfg.TTS, cfg.VAD)
	}
}

func TestSaveRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &Config{
		LLM: LLMConfig{
			Provider: "openai",
			BaseURL:  "https://llm.example.com/v1",
			Model:    "gpt-4o-mini",
			APIKey:   "sk-llm",
		},
		ASR: ASRConfig{
			Provider: "openai",
			BaseURL:  "https://asr.example.com/v1",
			Model:    "whisper-1",
			APIKey:   "sk-asr",
		},
		TTS: TTSConfig{
			Provider:   "openai",
			BaseURL:    "https://tts.example.com/v1",
			Model:      "tts-1",
			APIKey:     "sk-tts",
			Voice:      "alloy",
			Format:     "pcm",
			SampleRate: 24000,
		},
		VAD:       VADConfig{Threshold: 600, SilenceMS: 700, SampleRate: 16000},
		Interview: interview.Constraint{Persona: "interviewer"},
	}
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat saved config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("saved config permissions = %o, want 600", info.Mode().Perm())
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.LLM.Model != "gpt-4o-mini" || loaded.LLM.APIKey != "sk-llm" ||
		loaded.ASR.Model != "whisper-1" || loaded.TTS.Voice != "alloy" ||
		loaded.VAD.SilenceMS != 700 || loaded.Interview.Persona != "interviewer" {
		t.Fatalf("unexpected round-trip config: %+v", loaded)
	}
}

func TestNormalizeValidatesAudio(t *testing.T) {
	bad := &Config{VAD: VADConfig{SampleRate: 44100}}
	if err := Normalize(bad); err == nil {
		t.Fatalf("expected error for unsupported vad sample rate")
	}
	ok := &Config{}
	if err := Normalize(ok); err != nil {
		t.Fatalf("Normalize defaults: %v", err)
	}
	if ok.TTS.Format != "pcm" || ok.TTS.SampleRate != 24000 || ok.VAD.SampleRate != 16000 {
		t.Fatalf("unexpected normalized defaults: %+v", ok)
	}
}

func TestPlaybackMode(t *testing.T) {
	cfg := &Config{}
	if err := Normalize(cfg); err != nil || cfg.TTS.PlaybackMode != "whole" {
		t.Fatalf("default: %v, %q", err, cfg.TTS.PlaybackMode)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, mode := range []string{"whole", "sentence", "other"} {
		cfg.TTS.PlaybackMode = mode
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		got, err := Load(path)
		if mode == "other" {
			if err == nil || Normalize(cfg) == nil {
				t.Fatal("accepted invalid mode")
			}
		} else if err != nil || Normalize(cfg) != nil || got.TTS.PlaybackMode != mode {
			t.Fatalf("round trip %q: %v", mode, err)
		}
	}
}

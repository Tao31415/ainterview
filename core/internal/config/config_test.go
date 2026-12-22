package config

import (
	"os"
	"path/filepath"
	"testing"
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

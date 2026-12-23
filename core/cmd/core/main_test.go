package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func TestConfigHandlerRedactsAPIKey(t *testing.T) {
	cfg := &config.Config{
		LLM: config.LLMConfig{
			Provider: "openai",
			BaseURL:  "https://api.example.com/v1",
			Model:    "gpt-4o-mini",
			APIKey:   "sk-super-secret",
		},
		Interview: interview.Constraint{
			Persona: "You are a senior interviewer.",
			Rubric: []interview.RubricDimension{
				{Name: "depth", Weight: 0.6, Criteria: "Depth of reasoning."},
			},
			QuestionBank: []string{"Explain your hardest project."},
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/config", nil)
	rec := httptest.NewRecorder()
	configHandler(cfg)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "sk-super-secret") {
		t.Fatalf("response leaked api key: %s", rec.Body.String())
	}

	var got struct {
		LLM struct {
			Provider  string `json:"provider"`
			BaseURL   string `json:"base_url"`
			Model     string `json:"model"`
			APIKeySet bool   `json:"api_key_set"`
			APIKey    string `json:"api_key"`
		} `json:"llm"`
		Interview interview.Constraint `json:"interview"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.LLM.Provider != "openai" || got.LLM.Model != "gpt-4o-mini" || got.LLM.BaseURL != "https://api.example.com/v1" {
		t.Fatalf("unexpected llm view: %+v", got.LLM)
	}
	if !got.LLM.APIKeySet {
		t.Fatalf("expected api_key_set=true, got response %s", rec.Body.String())
	}
	if got.LLM.APIKey != "" {
		t.Fatalf("expected empty api_key, got %q", got.LLM.APIKey)
	}
	if got.Interview.Persona != "You are a senior interviewer." || len(got.Interview.Rubric) != 1 || len(got.Interview.QuestionBank) != 1 {
		t.Fatalf("unexpected interview view: %+v", got.Interview)
	}
}

func TestConfigHandlerReportsMissingAPIKey(t *testing.T) {
	cfg := &config.Config{}

	req := httptest.NewRequest(http.MethodGet, "/config", nil)
	rec := httptest.NewRecorder()
	configHandler(cfg)(rec, req)

	if !strings.Contains(rec.Body.String(), `"api_key_set":false`) {
		t.Fatalf("expected api_key_set=false, got %s", rec.Body.String())
	}
}

func TestScoreHandlerReturnsLatestScore(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	req := httptest.NewRequest(http.MethodGet, "/score", nil)
	rec := httptest.NewRecorder()
	scoreHandler(store)(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 with no score, got %d", rec.Code)
	}

	if err := store.SaveScore(storage.Score{
		SessionID: "s1",
		Overall:   88,
		Dimensions: []storage.DimensionScore{
			{Name: "depth", Score: 90},
			{Name: "clarity", Score: 85},
		},
	}); err != nil {
		t.Fatalf("SaveScore: %v", err)
	}

	req = httptest.NewRequest(http.MethodGet, "/score", nil)
	rec = httptest.NewRecorder()
	scoreHandler(store)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var got scoreResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode score: %v", err)
	}
	if got.SessionID != "s1" || got.Overall != 88 || len(got.Dimensions) != 2 {
		t.Fatalf("unexpected score response: %+v", got)
	}
	if got.Dimensions[0].Name != "depth" || got.Dimensions[0].Score != 90 || got.CreatedAt == 0 {
		t.Fatalf("unexpected score details: %+v", got)
	}
}

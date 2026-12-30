package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

func TestConfigHandlerRedactsAPIKey(t *testing.T) {
	cfg := &config.Config{
		LLM: config.LLMConfig{
			Provider: "openai",
			BaseURL:  "https://api.example.com/v1",
			Model:    "gpt-4o-mini",
			APIKey:   "sk-super-secret",
		},
		ASR: config.ASRConfig{
			Provider: "openai",
			BaseURL:  "https://asr.example.com/v1",
			Model:    "whisper-1",
			APIKey:   "sk-asr-secret",
		},
		TTS: config.TTSConfig{
			Provider:   "openai",
			BaseURL:    "https://tts.example.com/v1",
			Model:      "tts-1",
			APIKey:     "sk-tts-secret",
			Voice:      "alloy",
			Format:     "pcm",
			SampleRate: 24000,
		},
		VAD: config.VADConfig{
			Threshold:  600,
			SilenceMS:  700,
			SampleRate: 16000,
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
	if strings.Contains(rec.Body.String(), "sk-asr-secret") || strings.Contains(rec.Body.String(), "sk-tts-secret") {
		t.Fatalf("response leaked asr/tts api key: %s", rec.Body.String())
	}

	var got struct {
		LLM struct {
			Provider  string `json:"provider"`
			BaseURL   string `json:"base_url"`
			Model     string `json:"model"`
			APIKeySet bool   `json:"api_key_set"`
			APIKey    string `json:"api_key"`
		} `json:"llm"`
		ASR struct {
			Provider  string `json:"provider"`
			BaseURL   string `json:"base_url"`
			Model     string `json:"model"`
			APIKeySet bool   `json:"api_key_set"`
			APIKey    string `json:"api_key"`
		} `json:"asr"`
		TTS struct {
			Provider   string `json:"provider"`
			BaseURL    string `json:"base_url"`
			Model      string `json:"model"`
			APIKeySet  bool   `json:"api_key_set"`
			Voice      string `json:"voice"`
			Format     string `json:"format"`
			SampleRate int    `json:"sample_rate"`
		} `json:"tts"`
		VAD       config.VADConfig     `json:"vad"`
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
	if got.ASR.Provider != "openai" || got.ASR.BaseURL != "https://asr.example.com/v1" || got.ASR.Model != "whisper-1" || !got.ASR.APIKeySet || got.ASR.APIKey != "" {
		t.Fatalf("unexpected asr view: %+v", got.ASR)
	}
	if got.TTS.Provider != "openai" || got.TTS.Voice != "alloy" || got.TTS.Format != "pcm" || got.TTS.SampleRate != 24000 || !got.TTS.APIKeySet {
		t.Fatalf("unexpected tts view: %+v", got.TTS)
	}
	if got.VAD.Threshold != 600 || got.VAD.SilenceMS != 700 || got.VAD.SampleRate != 16000 {
		t.Fatalf("unexpected vad view: %+v", got.VAD)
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
	var got struct {
		ASR struct {
			APIKeySet bool `json:"api_key_set"`
		} `json:"asr"`
		TTS struct {
			APIKeySet bool `json:"api_key_set"`
		} `json:"tts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if got.ASR.APIKeySet || got.TTS.APIKeySet {
		t.Fatalf("expected asr/tts api_key_set=false, got %+v", got)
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

	id, err := store.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EndSession(); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScore(storage.Score{
		SessionID: id,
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
	if got.SessionID != id || got.Overall != 88 || len(got.Dimensions) != 2 {
		t.Fatalf("unexpected score response: %+v", got)
	}
	if got.Dimensions[0].Name != "depth" || got.Dimensions[0].Score != 90 || got.CreatedAt == 0 {
		t.Fatalf("unexpected score details: %+v", got)
	}
}

func TestSessionsHandlersListAndDetail(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	firstID, err := store.StartSession()
	if err != nil {
		t.Fatalf("StartSession first: %v", err)
	}
	if err := store.SaveMessage("user", "first question"); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if err := store.EndSession(); err != nil {
		t.Fatalf("EndSession first: %v", err)
	}
	secondID, err := store.StartSession()
	if err != nil {
		t.Fatalf("StartSession second: %v", err)
	}
	if err := store.SaveMessage("user", "second question"); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if err := store.SaveMessage("assistant", "second answer"); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	if err := store.EndSession(); err != nil {
		t.Fatalf("EndSession second: %v", err)
	}
	if err := store.SaveScore(storage.Score{
		SessionID:  secondID,
		Overall:    91,
		Dimensions: []storage.DimensionScore{{Name: "depth", Score: 92}},
	}); err != nil {
		t.Fatalf("SaveScore: %v", err)
	}

	rec := httptest.NewRecorder()
	sessionsHandler(store)(rec, httptest.NewRequest(http.MethodGet, "/sessions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d: %s", rec.Code, rec.Body.String())
	}
	var list []sessionSummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 sessions, got %+v", list)
	}
	byID := map[string]sessionSummaryResponse{}
	for _, item := range list {
		byID[item.SessionID] = item
	}
	if got := byID[secondID]; !got.Scored || got.Overall == nil || *got.Overall != 91 {
		t.Fatalf("unexpected scored session: %+v", got)
	}
	if got := byID[firstID]; got.Scored {
		t.Fatalf("expected unscored first session, got %+v", got)
	}

	rec = httptest.NewRecorder()
	sessionDetailHandler(store)(rec, httptest.NewRequest(http.MethodGet, "/sessions/"+secondID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", rec.Code, rec.Body.String())
	}
	var detail sessionDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.SessionID != secondID || len(detail.Messages) != 2 || detail.Score == nil || detail.Score.Overall != 91 {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if detail.Messages[0].ID == 0 || detail.Messages[0].Text != "second question" {
		t.Fatalf("unexpected detail messages: %+v", detail.Messages)
	}

	rec = httptest.NewRecorder()
	sessionDetailHandler(store)(rec, httptest.NewRequest(http.MethodGet, "/sessions/missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing session, got %d", rec.Code)
	}
}

func TestConfigUpdateMergesSecretsAndPersists(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	cfgPath := dir + "/config.yaml"
	app := &coreApp{
		conversation: transport.NewConversation(session.NewSession(0), store),
		configPath:   cfgPath,
	}
	app.rebuild(&config.Config{
		LLM: config.LLMConfig{Provider: "openai", BaseURL: "https://old-llm/v1", Model: "old", APIKey: "sk-old-llm"},
		ASR: config.ASRConfig{Provider: "openai", BaseURL: "https://old-asr/v1", Model: "whisper-1", APIKey: "sk-old-asr"},
		TTS: config.TTSConfig{Provider: "openai", BaseURL: "https://old-tts/v1", Model: "tts-1", APIKey: "sk-old-tts", Voice: "alloy", Format: "pcm", SampleRate: 24000},
		VAD: config.VADConfig{Threshold: 500, SilenceMS: 600, SampleRate: 16000},
	})

	update := map[string]any{
		"llm": map[string]any{"provider": "openai", "base_url": "https://new-llm/v1", "model": "new-model", "api_key": ""},
		"asr": map[string]any{"provider": "openai", "base_url": "https://new-asr/v1", "model": "whisper-1", "api_key": "sk-new-asr"},
		"tts": map[string]any{"provider": "openai", "base_url": "https://new-tts/v1", "model": "tts-1", "voice": "nova", "format": "pcm", "sample_rate": 24000, "api_key": ""},
		"vad": map[string]any{"threshold": 650, "silence_ms": 750, "sample_rate": 24000},
		"interview": map[string]any{
			"persona":       "new persona",
			"rubric":        []any{map[string]any{"name": "depth", "weight": 1.0, "criteria": "depth"}},
			"question_bank": []string{"q1"},
		},
	}
	body, err := json.Marshal(update)
	if err != nil {
		t.Fatalf("marshal update: %v", err)
	}
	rec := httptest.NewRecorder()
	app.handleConfig(rec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /config status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-") {
		t.Fatalf("PUT response leaked secret: %s", rec.Body.String())
	}

	current := app.currentConfig()
	if current.LLM.Model != "new-model" || current.LLM.APIKey != "sk-old-llm" {
		t.Fatalf("expected new model with preserved key, got %+v", current.LLM)
	}
	if current.ASR.APIKey != "sk-new-asr" || current.TTS.APIKey != "sk-old-tts" {
		t.Fatalf("unexpected merged secrets: asr=%+v tts=%+v", current.ASR, current.TTS)
	}
	if current.VAD.Threshold != 650 || current.VAD.SilenceMS != 750 || current.VAD.SampleRate != 24000 {
		t.Fatalf("unexpected updated vad: %+v", current.VAD)
	}

	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load persisted config: %v", err)
	}
	if loaded.LLM.Model != "new-model" || loaded.LLM.APIKey != "sk-old-llm" ||
		loaded.ASR.APIKey != "sk-new-asr" || loaded.TTS.APIKey != "sk-old-tts" ||
		loaded.VAD.SampleRate != 24000 || loaded.Interview.Persona != "new persona" {
		t.Fatalf("unexpected persisted config: %+v", loaded)
	}

	rec = httptest.NewRecorder()
	app.handleConfig(rec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"vad":{"sample_rate":44100}}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid vad sample rate, got %d", rec.Code)
	}
	if app.currentConfig().VAD.SampleRate != 24000 {
		t.Fatalf("invalid update should not change runtime config")
	}
}

func TestConfigUpdateSwitchesProviders(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	cfgPath := dir + "/config.yaml"
	app := &coreApp{
		conversation: transport.NewConversation(session.NewSession(0), store),
		configPath:   cfgPath,
	}
	initial := &config.Config{
		LLM: config.LLMConfig{Provider: "openai", BaseURL: "https://llm.example/v1", Model: "gpt-4o-mini", APIKey: "sk-llm"},
		ASR: config.ASRConfig{Provider: "openai", BaseURL: "https://asr.example/v1", Model: "whisper-1", APIKey: "sk-asr"},
		TTS: config.TTSConfig{Provider: "openai", BaseURL: "https://tts.example/v1", Model: "tts-1", APIKey: "sk-tts", Voice: "alloy", Format: "pcm", SampleRate: 24000},
		VAD: config.VADConfig{Threshold: 500, SilenceMS: 600, SampleRate: 16000},
	}
	if err := app.rebuild(initial); err != nil {
		t.Fatalf("rebuild: %v", err)
	}

	native := *initial
	native.LLM.Provider = "anthropic"
	native.LLM.BaseURL = "https://anthropic.example"
	native.LLM.Model = "claude-test"
	native.ASR.Provider = "deepgram"
	native.ASR.BaseURL = "https://deepgram.example"
	native.ASR.Model = "nova-3"
	native.TTS.Provider = "elevenlabs"
	native.TTS.BaseURL = "https://elevenlabs.example"
	native.TTS.Voice = "voice123"
	body, err := json.Marshal(&native)
	if err != nil {
		t.Fatalf("marshal native config: %v", err)
	}
	rec := httptest.NewRecorder()
	app.handleConfig(rec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT native providers status = %d: %s", rec.Code, rec.Body.String())
	}
	current := app.currentConfig()
	if current.LLM.Provider != "anthropic" || current.ASR.Provider != "deepgram" || current.TTS.Provider != "elevenlabs" {
		t.Fatalf("runtime providers not switched: llm=%q asr=%q tts=%q", current.LLM.Provider, current.ASR.Provider, current.TTS.Provider)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load persisted config: %v", err)
	}
	if loaded.LLM.Provider != "anthropic" || loaded.ASR.Provider != "deepgram" || loaded.TTS.Provider != "elevenlabs" {
		t.Fatalf("persisted providers not switched: %+v", loaded)
	}

	bad := native
	bad.LLM.Provider = "bogus"
	body, err = json.Marshal(&bad)
	if err != nil {
		t.Fatalf("marshal bad config: %v", err)
	}
	rec = httptest.NewRecorder()
	app.handleConfig(rec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(string(body))))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `unsupported llm provider "bogus"`) {
		t.Fatalf("invalid provider: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if app.currentConfig().LLM.Provider != "anthropic" {
		t.Fatalf("invalid provider should not change runtime config")
	}
	loaded, err = config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload persisted config: %v", err)
	}
	if loaded.LLM.Provider != "anthropic" {
		t.Fatalf("invalid provider should not overwrite config file")
	}
}

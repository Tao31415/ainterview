package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

func main() {
	addr := envOr("CORE_ADDR", "127.0.0.1:8787")
	configPath := envOr("CORE_CONFIG", "config.yaml")
	dataDir := envOr("CORE_DATA_DIR", "data")

	cfg, err := config.Load(configPath)
	if err != nil {
		log.Printf("core: config load failed (%v), using defaults", err)
		cfg = config.Default()
	}
	llm := model.NewLLMClient(cfg.LLM)
	asr := model.NewASRClient(cfg.ASR)
	tts := model.NewTTSClient(cfg.TTS)
	sess := session.NewSession(0)
	scorer := analysis.NewScorer(llm, cfg.Interview.Rubric)
	store, err := storage.NewStore(
		filepath.Join(dataDir, "ainterview.db"),
		filepath.Join(dataDir, "audio"),
	)
	if err != nil {
		log.Fatalf("core: open storage: %v", err)
	}
	defer store.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", healthHandler)
	mux.HandleFunc("/config", configHandler(cfg))
	mux.HandleFunc("/ws", transport.NewServer(llm, asr, tts, sess, store, cfg.Interview, scorer, cfg.VAD, cfg.TTS.SampleRate).Handle)

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("core listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("core server error: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("core shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("core shutdown error: %v", err)
	}
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// configHandler returns the current configuration for display in the UI. The
// API key itself is never sent to the client, only whether one is configured.
func configHandler(cfg *config.Config) http.HandlerFunc {
	type llmView struct {
		Provider  string `json:"provider"`
		BaseURL   string `json:"base_url"`
		Model     string `json:"model"`
		APIKeySet bool   `json:"api_key_set"`
	}
	type view struct {
		LLM       llmView              `json:"llm"`
		Interview interview.Constraint `json:"interview"`
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(view{
			LLM: llmView{
				Provider:  cfg.LLM.Provider,
				BaseURL:   cfg.LLM.BaseURL,
				Model:     cfg.LLM.Model,
				APIKeySet: cfg.LLM.APIKey != "",
			},
			Interview: cfg.Interview,
		})
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

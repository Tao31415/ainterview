package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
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
		if !errors.Is(err, os.ErrNotExist) {
			log.Print("core: could not load config, using defaults")
		}
		cfg = config.Default()
	}
	store, err := storage.NewStore(
		filepath.Join(dataDir, "ainterview.db"),
		filepath.Join(dataDir, "audio"),
	)
	if err != nil {
		log.Fatalf("core: open storage: %v", err)
	}
	defer store.Close()
	if _, err := store.EnsurePracticeConfig(cfg.Interview); err != nil {
		log.Fatalf("core: import practice config: %v", err)
	}
	conversation, err := restoreConversation(store)
	if err != nil {
		log.Fatalf("core: load active session messages: %v", err)
	}
	app := &coreApp{conversation: conversation, configPath: configPath}
	providers, err := model.NewProviders(cfg)
	if err != nil {
		log.Fatalf("core: %s", providerConfigError(cfg, err))
	}
	app.rebuildWith(cfg, providers)

	srv := &http.Server{
		Addr:              addr,
		Handler:           app.routes(store),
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

// Replay only the active session. Never accept follow-ups with incomplete
// context if the persisted messages cannot be read.
func restoreConversation(store *storage.Store) (*transport.Conversation, error) {
	sess := session.NewSession(0)
	if id := store.SessionID(); id != "" {
		msgs, err := store.Messages(id)
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			sess.AddMessage(m.Role, m.Content)
		}
	}
	return transport.NewConversation(sess, store), nil
}

func (app *coreApp) routes(store *storage.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", healthHandler)
	mux.HandleFunc("/config", app.handleConfig)
	practices := practiceAPI{store: store}
	mux.HandleFunc("/practice-configs", practices.handlePracticeConfigs)
	mux.HandleFunc("/practice-configs/", practices.handlePracticeConfig)
	mux.HandleFunc("/score", scoreHandler(store))
	mux.HandleFunc("/sessions", sessionsHandler(store))
	mux.HandleFunc("/sessions/", sessionDetailHandler(store))
	reads := &sessionReads{active: make(map[*http.Request]context.CancelFunc)}
	mux.HandleFunc("/sessions/pending-cleanups", pendingCleanupsHandler(store))
	mux.HandleFunc("/sessions/{id}/deletion", deletionHandler(app.conversation, reads))
	mux.HandleFunc("GET /sessions/{id}/rescore", reads.track(app.previewRerun))
	mux.HandleFunc("/sessions/{id}/comparison/{source}", reads.track(comparisonHandler(store)))
	mux.HandleFunc("/sessions/{id}/delivery", reads.track(deliveryHandler(store)))
	mux.HandleFunc("/sessions/{id}/export", reads.track(sessionExportHandler(store)))
	mux.HandleFunc("/sessions/{id}/review", reviewHandler(store, app.conversation.ReviewChanged))
	mux.HandleFunc("/sessions/{id}/messages/{mid}/audio", reads.track(answerAudioHandler(store)))
	mux.HandleFunc("/ws", app.handleWS)

	return mux
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

type coreApp struct {
	mu           sync.RWMutex
	updateMu     sync.Mutex
	cfg          *config.Config
	ws           *transport.Server
	conversation *transport.Conversation
	configPath   string
}

func (a *coreApp) currentConfig() *config.Config {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg
}

func (a *coreApp) rebuild(cfg *config.Config) error {
	providers, err := model.NewProviders(cfg)
	if err != nil {
		return err
	}
	a.rebuildWith(cfg, providers)
	return nil
}

func (a *coreApp) rebuildWith(cfg *config.Config, providers *model.Providers) {
	scorer := analysis.NewScorer(providers.LLM, cfg.Interview.Rubric)
	server := transport.NewServer(providers, a.conversation, cfg.Interview, scorer, cfg.VAD, cfg.TTS.SampleRate)
	a.mu.Lock()
	a.cfg = cfg
	a.conversation.SetPlaybackMode(cfg.TTS.PlaybackMode)
	a.ws = server
	a.mu.Unlock()
}

func (a *coreApp) handleWS(w http.ResponseWriter, r *http.Request) {
	a.mu.RLock()
	server := a.ws
	a.mu.RUnlock()
	server.Handle(w, r)
}

func (a *coreApp) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeConfigView(w, a.currentConfig())
	case http.MethodPut:
		a.updateConfig(w, r)
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *coreApp) updateConfig(w http.ResponseWriter, r *http.Request) {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()

	// The model editor omits interview. Preserve the legacy YAML section
	// for v1 clients, without syncing model saves back into SQLite practices.
	var decoded *struct {
		config.Config
		Interview *interview.Constraint `json:"interview"`
	}
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&decoded); err != nil || decoded == nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "配置格式有误，请检查各字段类型", http.StatusBadRequest)
		return
	}
	next := decoded.Config
	current := a.currentConfig()
	next.Interview = current.Interview
	if decoded.Interview != nil {
		next.Interview = *decoded.Interview
	}
	if next.LLM.APIKey == "" {
		next.LLM.APIKey = current.LLM.APIKey
	}
	if next.ASR.APIKey == "" {
		next.ASR.APIKey = current.ASR.APIKey
	}
	if next.TTS.APIKey == "" {
		next.TTS.APIKey = current.TTS.APIKey
	}
	if err := config.Normalize(&next); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	providers, err := model.NewProviders(&next)
	if err != nil {
		http.Error(w, providerConfigError(&next, err), http.StatusBadRequest)
		return
	}
	if err := config.Save(a.configPath, &next); err != nil {
		http.Error(w, "无法写入配置文件，请检查目录权限", http.StatusInternalServerError)
		return
	}
	a.rebuildWith(&next, providers)
	writeConfigView(w, &next)
}

// Adapter construction errors can include a rejected provider name or URL.
// Do not repeat a configured key even if pasted into the wrong field.
func providerConfigError(cfg *config.Config, err error) string {
	message := err.Error()
	for _, key := range []string{cfg.LLM.APIKey, cfg.ASR.APIKey, cfg.TTS.APIKey} {
		if key != "" && strings.Contains(strings.ToLower(message), strings.ToLower(key)) {
			return "模型配置有误，请检查服务商名称和地址"
		}
	}
	return message
}

type providerView struct {
	Provider  string `json:"provider"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	APIKeySet bool   `json:"api_key_set"`
}

type ttsView struct {
	PlaybackMode string `json:"playback_mode"`
	Provider     string `json:"provider"`
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	APIKeySet    bool   `json:"api_key_set"`
	Voice        string `json:"voice"`
	Format       string `json:"format"`
	SampleRate   int    `json:"sample_rate"`
}

type configView struct {
	LLM       providerView         `json:"llm"`
	ASR       providerView         `json:"asr"`
	TTS       ttsView              `json:"tts"`
	VAD       config.VADConfig     `json:"vad"`
	Interview interview.Constraint `json:"interview"`
}

func buildConfigView(cfg *config.Config) configView {
	constraint := cfg.Interview
	if constraint.Rubric == nil {
		constraint.Rubric = []interview.RubricDimension{}
	}
	if constraint.QuestionBank == nil {
		constraint.QuestionBank = []string{}
	}
	// Do not echo userinfo or query parameters from an existing YAML file.
	displayURL := func(raw string) string {
		if !config.ValidBaseURL(raw) {
			return ""
		}
		return raw
	}
	return configView{
		LLM: providerView{
			Provider:  cfg.LLM.Provider,
			BaseURL:   displayURL(cfg.LLM.BaseURL),
			Model:     cfg.LLM.Model,
			APIKeySet: cfg.LLM.APIKey != "",
		},
		ASR: providerView{
			Provider:  cfg.ASR.Provider,
			BaseURL:   displayURL(cfg.ASR.BaseURL),
			Model:     cfg.ASR.Model,
			APIKeySet: cfg.ASR.APIKey != "",
		},
		TTS: ttsView{
			PlaybackMode: cfg.TTS.PlaybackMode,
			Provider:     cfg.TTS.Provider,
			BaseURL:      displayURL(cfg.TTS.BaseURL),
			Model:        cfg.TTS.Model,
			APIKeySet:    cfg.TTS.APIKey != "",
			Voice:        cfg.TTS.Voice,
			Format:       cfg.TTS.Format,
			SampleRate:   cfg.TTS.SampleRate,
		},
		VAD:       cfg.VAD,
		Interview: constraint,
	}
}

func writeConfigView(w http.ResponseWriter, cfg *config.Config) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(buildConfigView(cfg))
}

// configHandler returns the current configuration for display in the UI. The
// API key itself is never sent to the client, only whether one is configured.
func configHandler(cfg *config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeConfigView(w, cfg)
	}
}

type scoreDimensionResponse struct {
	Name  string  `json:"name"`
	Score float64 `json:"score"`
}

type scoreResponse struct {
	SessionID  string                   `json:"session_id"`
	Overall    float64                  `json:"overall"`
	Dimensions []scoreDimensionResponse `json:"dimensions"`
	CreatedAt  int64                    `json:"created_at"`
}

func toScoreResponse(sc storage.Score) scoreResponse {
	dims := make([]scoreDimensionResponse, 0, len(sc.Dimensions))
	for _, d := range sc.Dimensions {
		dims = append(dims, scoreDimensionResponse{Name: d.Name, Score: d.Score})
	}
	return scoreResponse{
		SessionID:  sc.SessionID,
		Overall:    sc.Overall,
		Dimensions: dims,
		CreatedAt:  sc.CreatedAt.UnixMilli(),
	}
}

// scoreHandler returns the most recently saved score for display in the UI,
// or 404 when no session has been scored yet.
func scoreHandler(store *storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		sc, err := store.LatestScore()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if sc.SessionID == "" {
			http.Error(w, "no score yet", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(toScoreResponse(sc))
	}
}

type sessionSummaryResponse struct {
	storage.ScoreState
	SessionID      string                  `json:"session_id"`
	StartedAt      int64                   `json:"started_at"`
	EndedAt        int64                   `json:"ended_at"`
	Overall        *float64                `json:"overall"`
	Scored         bool                    `json:"scored"`
	PracticeConfig *storage.PracticeConfig `json:"practice_config"`
}

type sessionMessageResponse struct {
	Audio *storage.AnswerAudio `json:"audio,omitempty"`
	ID    int64                `json:"id"`
	Role  string               `json:"role"`
	Text  string               `json:"text"`
}

type sessionDetailResponse struct {
	Retake           *storage.RetakeSource `json:"retake,omitempty"`
	Reports          []reportResponse      `json:"reports"`
	RecordingDeleted bool                  `json:"recording_deleted,omitempty"`
	Review           *storage.Review       `json:"review,omitempty"`
	storage.ScoreState
	Finalization   *storage.Finalization    `json:"finalization,omitempty"`
	SessionID      string                   `json:"session_id"`
	Messages       []sessionMessageResponse `json:"messages"`
	Score          *scoreResponse           `json:"score"`
	PracticeConfig *storage.PracticeConfig  `json:"practice_config"`
}

// sessionsHandler lists ended sessions with their latest score summary.
func sessionsHandler(store *storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		items, err := store.ListSessions()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out := make([]sessionSummaryResponse, 0, len(items))
		for _, item := range items {
			var overall *float64
			if item.Scored {
				overall = &item.Overall
			}
			out = append(out, sessionSummaryResponse{
				ScoreState:     item.ScoreState,
				SessionID:      item.ID,
				StartedAt:      item.StartedAt.UnixMilli(),
				EndedAt:        item.EndedAt.UnixMilli(),
				Overall:        overall,
				Scored:         item.Scored,
				PracticeConfig: item.Practice,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// sessionDetailHandler returns one session's transcript and latest score.
func sessionDetailHandler(store *storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := strings.TrimPrefix(r.URL.Path, "/sessions/")
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return
		}
		deleted, err := store.RecordingDeleted(id)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		review, err := store.Review(id)
		if err != nil && !errors.Is(err, storage.ErrReviewActive) {
			http.Error(w, "无法读取复盘", 500)
			return
		}
		msgs, err := store.Messages(id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var recordings map[int64]*storage.AnswerAudio
		if review != nil {
			// An unavailable recording must never hide the transcript or score.
			recordings, err = store.AnswerRecordings(id)
			if err != nil {
				log.Print("core: cannot read answer recording index")
			}
		}
		messages := make([]sessionMessageResponse, 0, len(msgs))
		for _, m := range msgs {
			messages = append(messages, sessionMessageResponse{ID: m.ID, Audio: recordings[m.ID], Role: m.Role, Text: m.Content})
		}
		state, scores, err := store.SessionReports(id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		score, reports := reportResponses(scores)
		finalization, err := store.Finalization(id)
		if err != nil {
			http.Error(w, "cannot read finalization", http.StatusInternalServerError)
			return
		}
		practice, _, err := store.SessionPracticeConfig(id)
		if err != nil {
			http.Error(w, "无法读取本场练习配置", http.StatusInternalServerError)
			return
		}
		source, err := store.SessionRetake(id)
		if err != nil {
			http.Error(w, "无法读取重练来源", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sessionDetailResponse{
			Retake:           source,
			RecordingDeleted: deleted, Review: review,
			ScoreState:     state,
			Finalization:   finalization,
			SessionID:      id,
			Messages:       messages,
			Score:          score,
			Reports:        reports,
			PracticeConfig: practice,
		})
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

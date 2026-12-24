package transport

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Server handles WebSocket connections on the duplex channel.
type Server struct {
	llm           model.LLM
	asr           model.ASR
	tts           model.TTS
	sess          *session.Session
	store         *storage.Store
	constraint    interview.Constraint
	scorer        *analysis.Scorer
	vadConfig     config.VADConfig
	ttsSampleRate int
}

// NewServer creates a transport server.
func NewServer(llm model.LLM, asr model.ASR, tts model.TTS, sess *session.Session, store *storage.Store, constraint interview.Constraint, scorer *analysis.Scorer, vadCfg config.VADConfig, ttsSampleRate int) *Server {
	return &Server{llm: llm, asr: asr, tts: tts, sess: sess, store: store, constraint: constraint, scorer: scorer, vadConfig: vadCfg, ttsSampleRate: ttsSampleRate}
}

// Handle upgrades an HTTP request to a WebSocket connection and serves the
// duplex channel until the client disconnects.
func (s *Server) Handle(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		log.Printf("transport: accept websocket: %v", err)
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	ctx := r.Context()
	log.Printf("transport: client connected")

	if err := writeEnvelope(ctx, conn, Envelope{Type: FrameHello}); err != nil {
		log.Printf("transport: send hello: %v", err)
		return
	}
	if err := writeEnvelope(ctx, conn, Envelope{Type: FrameSessionSnapshot, Data: s.snapshot()}); err != nil {
		log.Printf("transport: send snapshot: %v", err)
		return
	}
	// Browsers without WebCodecs select the 48kHz mono S16LE PCM fallback via
	// /ws?audio=pcm; the default remains Opus packets.
	pcmMode := r.URL.Query().Get("audio") == "pcm"
	v, err := newVoicePipeline(conn, s.asr, s.tts, s.llm, s.sess, s.store, s.constraint, s.vadConfig, s.ttsSampleRate, pcmMode)
	if err != nil {
		log.Printf("transport: init voice pipeline: %v", err)
		return
	}

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			log.Printf("transport: client disconnected: %v", err)
			return
		}
		if typ == websocket.MessageBinary {
			// Audio frames: uplink Opus packets decoded and fed to voice pipeline.
			v.feed(ctx, data)
			continue
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			_ = writeEnvelope(ctx, conn, Envelope{
				Type: FrameError,
				Data: ErrorPayload{Message: "invalid frame: " + err.Error()},
			})
			continue
		}
		s.handleFrame(ctx, v, env)
	}
}

// snapshot builds the session state sent to every new connection. It prefers
// the active session and falls back to the most recently ended session.
func (s *Server) snapshot() SessionSnapshotData {
	sessionID := s.store.SessionID()
	status := StatusIdle
	if sessionID == "" {
		endedID, err := s.store.LatestEndedSessionID()
		if err != nil {
			log.Printf("transport: snapshot latest session: %v", err)
		} else {
			sessionID = endedID
		}
	} else {
		status = StatusActive
	}
	messages := []SnapshotMessage{}
	if sessionID != "" {
		stored, err := s.store.Messages(sessionID)
		if err != nil {
			log.Printf("transport: snapshot messages: %v", err)
		} else {
			for _, m := range stored {
				messages = append(messages, SnapshotMessage{Role: m.Role, Text: m.Content})
			}
		}
	}
	return SessionSnapshotData{Status: status, SessionID: sessionID, Messages: messages}
}

// handleFrame routes a single control/event frame.
func (s *Server) handleFrame(ctx context.Context, v *voicePipeline, env Envelope) {
	switch env.Type {
	case FrameSessionStart:
		if _, err := s.store.StartSession(); err != nil {
			log.Printf("transport: start session storage: %v", err)
		}
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameSessionStatus,
			Data: SessionStatus{Status: StatusActive},
		})
	case FrameSessionEnd:
		sessionID := s.store.SessionID()
		s.sess.Reset()
		if err := s.store.EndSession(); err != nil {
			log.Printf("transport: end session storage: %v", err)
		}
		_ = v.writeEnv(ctx, Envelope{Type: FrameSessionIdle})
		go s.runScoring(sessionID, v)
	case FrameScoreRerun:
		s.handleScoreRerun(ctx, v)
	case FrameChatSend:
		s.handleChat(ctx, v, env)
	default:
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "unknown frame type: " + string(env.Type)},
		})
	}
}

// handleScoreRerun re-scores the most recently ended session using the current
// scorer configuration.
func (s *Server) handleScoreRerun(ctx context.Context, v *voicePipeline) {
	if s.scorer == nil {
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "scoring is not configured"},
		})
		return
	}
	sessionID, err := s.store.LatestEndedSessionID()
	if err != nil {
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: err.Error()},
		})
		return
	}
	if sessionID == "" {
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "no ended session to score"},
		})
		return
	}
	go s.runScoring(sessionID, v)
}

// handleChat handles a chat.send text frame by driving the shared response
// path (LLM + TTS) through the voice pipeline.
func (s *Server) handleChat(ctx context.Context, v *voicePipeline, env Envelope) {
	payload, ok := env.Data.(map[string]any)
	if !ok {
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "chat.send requires a text payload"},
		})
		return
	}
	text, _ := payload["text"].(string)
	v.respond(ctx, text)
}

// toModelMessages converts session messages to model messages.
func toModelMessages(messages []session.Message) []model.Message {
	out := make([]model.Message, len(messages))
	for i, m := range messages {
		out[i] = model.Message{Role: m.Role, Content: m.Content}
	}
	return out
}

// runScoring scores a finished session asynchronously: it reads the persisted
// transcript, scores it against the rubric, writes the result back, and pushes
// a score.result event to the UI.
func (s *Server) runScoring(sessionID string, v *voicePipeline) {
	if sessionID == "" || s.scorer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	msgs, err := s.store.Messages(sessionID)
	if err != nil {
		s.reportScoreError(v, err)
		return
	}
	score, err := s.scorer.Score(ctx, sessionID, msgs)
	if err != nil {
		s.reportScoreError(v, err)
		return
	}
	score.CreatedAt = time.Now()
	if err := s.store.SaveScore(score); err != nil {
		s.reportScoreError(v, err)
		return
	}
	if v != nil {
		_ = v.writeEnv(context.Background(), Envelope{
			Type: FrameScoreResult,
			Data: scoreResultData(score),
		})
	}
}

// reportScoreError logs a scoring failure and notifies the UI.
func (s *Server) reportScoreError(v *voicePipeline, err error) {
	log.Printf("transport: scoring: %v", err)
	if v != nil {
		_ = v.writeEnv(context.Background(), Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "scoring failed: " + err.Error()},
		})
	}
}

func scoreResultData(score storage.Score) ScoreResultData {
	dims := make([]ScoreDimensionData, 0, len(score.Dimensions))
	for _, d := range score.Dimensions {
		dims = append(dims, ScoreDimensionData{Name: d.Name, Score: d.Score})
	}
	return ScoreResultData{
		SessionID:  score.SessionID,
		Overall:    score.Overall,
		Dimensions: dims,
		CreatedAt:  score.CreatedAt.UnixMilli(),
	}
}

func writeEnvelope(ctx context.Context, conn *websocket.Conn, env Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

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
	v, err := newVoicePipeline(conn, s.asr, s.tts, s.llm, s.sess, s.store, s.constraint, s.vadConfig, s.ttsSampleRate)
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
		go s.runScoring(sessionID)
		_ = v.writeEnv(ctx, Envelope{Type: FrameSessionIdle})
	case FrameChatSend:
		s.handleChat(ctx, v, env)
	default:
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "unknown frame type: " + string(env.Type)},
		})
	}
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
// transcript, scores it against the rubric, and writes the result back.
func (s *Server) runScoring(sessionID string) {
	if sessionID == "" || s.scorer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	msgs, err := s.store.Messages(sessionID)
	if err != nil {
		log.Printf("transport: scoring read messages: %v", err)
		return
	}
	score, err := s.scorer.Score(ctx, sessionID, msgs)
	if err != nil {
		log.Printf("transport: scoring: %v", err)
		return
	}
	if err := s.store.SaveScore(score); err != nil {
		log.Printf("transport: save score: %v", err)
	}
}

func writeEnvelope(ctx context.Context, conn *websocket.Conn, env Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

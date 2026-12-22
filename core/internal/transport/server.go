package transport

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Server handles WebSocket connections on the duplex channel.
type Server struct {
	audio *audio.Pipeline
	llm   model.LLM
	sess  *session.Session
	store *storage.Store
	constraint interview.Constraint
	scorer *analysis.Scorer
}

// NewServer creates a transport server.
func NewServer(llm model.LLM, sess *session.Session, store *storage.Store, constraint interview.Constraint, scorer *analysis.Scorer) *Server {
	return &Server{audio: audio.NewPipeline(), llm: llm, sess: sess, store: store, constraint: constraint, scorer: scorer}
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

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			log.Printf("transport: client disconnected: %v", err)
			return
		}
		if typ == websocket.MessageBinary {
			// Audio frames: route through the audio pipeline and send back
			// the downlink audio.
			downlink, events := s.audio.Process(ctx, data)
			if err := s.store.AppendAudio(data); err != nil {
				log.Printf("transport: persist audio: %v", err)
			}
			for _, ev := range events {
				if ev.Type == audio.EventBargeIn {
					if err := writeEnvelope(ctx, conn, Envelope{Type: FrameBargeIn}); err != nil {
						log.Printf("transport: write barge-in: %v", err)
						return
					}
				}
			}
			if len(downlink) > 0 {
				if err := conn.Write(ctx, websocket.MessageBinary, downlink); err != nil {
					log.Printf("transport: write downlink audio: %v", err)
					return
				}
			}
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
		s.handleFrame(ctx, conn, env)
	}
}

// handleFrame routes a single control/event frame.
func (s *Server) handleFrame(ctx context.Context, conn *websocket.Conn, env Envelope) {
	switch env.Type {
	case FrameSessionStart:
		if _, err := s.store.StartSession(); err != nil {
			log.Printf("transport: start session storage: %v", err)
		}
		_ = writeEnvelope(ctx, conn, Envelope{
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
		_ = writeEnvelope(ctx, conn, Envelope{Type: FrameSessionIdle})
	case FrameChatSend:
		s.handleChat(ctx, conn, env)
	default:
		_ = writeEnvelope(ctx, conn, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "unknown frame type: " + string(env.Type)},
		})
	}
}

// handleChat streams an LLM response for a chat.send frame.
func (s *Server) handleChat(ctx context.Context, conn *websocket.Conn, env Envelope) {
	payload, ok := env.Data.(map[string]any)
	if !ok {
		_ = writeEnvelope(ctx, conn, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "chat.send requires a text payload"},
		})
		return
	}
	text, _ := payload["text"].(string)

	s.sess.AddMessage("user", text)
	if err := s.store.SaveMessage("user", text); err != nil {
		log.Printf("transport: persist user message: %v", err)
	}
	conv := s.sess.BuildContext()

	system := s.constraint.SystemPrompt()
	if conv.Summary != "" {
		system += "\n\nConversation summary:\n" + conv.Summary
	}

	var response strings.Builder
	err := s.llm.StreamChat(ctx, system, toModelMessages(conv.Messages), func(delta string) error {
		response.WriteString(delta)
		return writeEnvelope(ctx, conn, Envelope{
			Type: FrameLLMDelta,
			Data: LLMDeltaData{Text: delta},
		})
	})
	if err != nil {
		_ = writeEnvelope(ctx, conn, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: err.Error()},
		})
		return
	}
	s.sess.AddMessage("assistant", response.String())
	if err := s.store.SaveMessage("assistant", response.String()); err != nil {
		log.Printf("transport: persist assistant message: %v", err)
	}
	_ = writeEnvelope(ctx, conn, Envelope{Type: FrameLLMEnd})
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

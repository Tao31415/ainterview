package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

var nextOwnerID atomic.Uint64

// Server handles WebSocket connections on the duplex channel.
type Server struct {
	providers *model.Providers
	*Conversation
	constraint    interview.Constraint
	scorer        *analysis.Scorer
	vadConfig     config.VADConfig
	ttsSampleRate int
	clientsMu     sync.Mutex
	clients       map[string]*voicePipeline
}

// NewServer creates a transport server.
func NewServer(providers *model.Providers, conversation *Conversation, constraint interview.Constraint, scorer *analysis.Scorer, vadCfg config.VADConfig, ttsSampleRate int) *Server {
	return &Server{
		providers: providers, Conversation: conversation, constraint: constraint,
		scorer: scorer, vadConfig: vadCfg, ttsSampleRate: ttsSampleRate,
		clients: map[string]*voicePipeline{},
	}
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

	ownerID := fmt.Sprintf("conn-%d", nextOwnerID.Add(1))
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer s.Conversation.release(ownerID)
	log.Printf("transport: client connected %s", ownerID)

	if err := writeEnvelope(ctx, conn, Envelope{Type: FrameHello}); err != nil {
		log.Printf("transport: send hello: %v", err)
		return
	}
	snapshot := s.snapshot(ctx, ownerID)
	if err := writeEnvelope(ctx, conn, Envelope{Type: FrameSessionSnapshot, Data: snapshot}); err != nil {
		log.Printf("transport: send snapshot: %v", err)
		return
	}
	// Browsers without WebCodecs select the 48kHz mono S16LE PCM fallback via
	// /ws?audio=pcm; the default remains Opus packets.
	pcmMode := r.URL.Query().Get("audio") == "pcm"
	v, err := newVoicePipeline(ownerID, conn, s.providers.ASR, s.providers.TTS, s.providers.LLM, s.Conversation, s.constraint, s.vadConfig, s.ttsSampleRate, pcmMode)
	if err != nil {
		log.Printf("transport: init voice pipeline: %v", err)
		return
	}

	if snapshot.Status == StatusActive && snapshot.Control {
		v.sessionID = snapshot.SessionID
	}
	s.register(v)
	defer s.unregister(ownerID)
	defer v.disconnect()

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
			_ = v.writeEnv(ctx, Envelope{
				Type: FrameError,
				Data: ErrorPayload{Message: "invalid frame: " + err.Error()},
			})
			continue
		}
		s.handleFrame(ctx, v, env)
	}
}

func (s *Server) register(v *voicePipeline) {
	s.clientsMu.Lock()
	s.clients[v.ownerID] = v
	s.clientsMu.Unlock()
}

func (s *Server) unregister(ownerID string) {
	s.clientsMu.Lock()
	delete(s.clients, ownerID)
	s.clientsMu.Unlock()
}

// broadcast keeps non-controller pages informed of session transitions so
// control and read-only views show the same status without granting write
// access.
func (s *Server) broadcast(ctx context.Context, typ FrameType, status SessionStatus, exclude string) {
	s.clientsMu.Lock()
	targets := make([]*voicePipeline, 0, len(s.clients))
	for ownerID, v := range s.clients {
		if ownerID != exclude {
			targets = append(targets, v)
		}
	}
	s.clientsMu.Unlock()
	for _, v := range targets {
		_ = v.writeEnv(ctx, Envelope{Type: typ, Data: status})
	}
}

// snapshot builds the session state sent to every new connection. It prefers
// the active session and falls back to the most recently ended session, and
// grants control when an active session has no live controller.
func (s *Server) snapshot(ctx context.Context, ownerID string) SessionSnapshotData {
	status, sessionID, control := s.Conversation.attach(ctx, ownerID)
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
	return SessionSnapshotData{Status: status, SessionID: sessionID, Control: control, Messages: messages}
}

// handleFrame routes a single control/event frame.
func (s *Server) handleFrame(ctx context.Context, v *voicePipeline, env Envelope) {
	switch env.Type {
	case FrameProviderCheck:
		s.handleProviderCheck(ctx, v, env)
	case FrameSessionStart:
		wasController := v.canWrite()
		hadActive := s.Conversation.activeSessionID() != ""
		claim, err := s.start(ctx, v.ownerID)
		if err != nil {
			v.fail(ctx, v.sessionID, err)
			return
		}
		if claim.Control {
			if v.sessionID != claim.SessionID || !wasController {
				if err := v.resetInput(); err != nil {
					v.fail(ctx, claim.SessionID, err)
					return
				}
			}
			v.sessionID = claim.SessionID
		} else {
			v.sessionID = ""
		}
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameSessionStatus,
			Data: SessionStatus{Status: StatusActive, SessionID: claim.SessionID, Control: claim.Control},
		})
		if claim.Control {
			if hadActive && !wasController {
				// A read-only page recovered an active session: refresh its transcript.
				_ = v.writeEnv(ctx, Envelope{Type: FrameSessionSnapshot, Data: s.snapshot(ctx, v.ownerID)})
			}
			s.broadcast(ctx, FrameSessionStatus, SessionStatus{Status: StatusActive, SessionID: claim.SessionID}, v.ownerID)
		}
	case FrameSessionEnd:
		if !v.canWrite() {
			v.readOnlyError(ctx, "当前页面不能结束会话。")
			return
		}
		id := v.sessionID
		ended, err := s.end(v.ownerID)
		if err != nil {
			v.fail(ctx, id, err)
			return
		}
		v.sessionID = ""
		_ = v.writeEnv(ctx, Envelope{Type: FrameSessionIdle, Data: SessionStatus{Status: StatusIdle, SessionID: id}})
		if ended {
			s.broadcast(ctx, FrameSessionIdle, SessionStatus{Status: StatusIdle, SessionID: id}, v.ownerID)
			go s.runScoring(id, v)
		}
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
	if !v.canWrite() {
		v.readOnlyError(ctx, "当前页面不能发言，请先开始会话或等待控制页释放。")
		return
	}
	payload, ok := env.Data.(map[string]any)
	if !ok {
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "chat.send requires a text payload"},
		})
		return
	}
	text, _ := payload["text"].(string)
	textOnly, _ := payload["text_only"].(bool)
	if !v.chat(text, textOnly) {
		_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{Message: "no active session on this connection"}})
	}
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
		s.reportScoreError(v, sessionID, err)
		return
	}
	score, err := s.scorer.Score(ctx, sessionID, msgs)
	if err != nil {
		s.reportScoreError(v, sessionID, err)
		return
	}
	score.CreatedAt = time.Now()
	if err := s.store.SaveScore(score); err != nil {
		s.reportScoreError(v, sessionID, err)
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
func (s *Server) reportScoreError(v *voicePipeline, sessionID string, err error) {
	reason := model.FailureMessage(err)
	log.Printf("transport: scoring: %s", reason)
	if v != nil {
		_ = v.writeEnv(context.Background(), Envelope{
			Type: FrameError,
			Data: ErrorPayload{SessionID: sessionID, Message: "scoring failed: " + reason},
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

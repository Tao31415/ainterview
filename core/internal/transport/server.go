package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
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
	// FinalizationTimeout bounds the wait for speech after the first end.
	FinalizationTimeout time.Duration
	providers           *model.Providers
	*Conversation
	constraint    interview.Constraint
	scorer        *analysis.Scorer
	vadConfig     config.VADConfig
	ttsSampleRate int
}

// NewServer creates a transport server.
func NewServer(providers *model.Providers, conversation *Conversation, constraint interview.Constraint, scorer *analysis.Scorer, vadCfg config.VADConfig, ttsSampleRate int) *Server {
	s := &Server{
		FinalizationTimeout: 5 * time.Second,
		providers:           providers, Conversation: conversation, constraint: constraint,
		scorer: scorer, vadConfig: vadCfg, ttsSampleRate: ttsSampleRate,
	}
	conversation.manualScoring.Store(&scoringService{providers: providers, scorer: scorer})
	conversation.resumeOnce.Do(s.resumeFinalization)
	return s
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
	// The default 32 KiB can reject a long CJK answer before it reaches
	// persistence. This wire limit is separate from the model text budget.
	conn.SetReadLimit(1 << 20)

	ownerID := fmt.Sprintf("conn-%d", nextOwnerID.Add(1))
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer s.Conversation.release(ownerID)
	log.Printf("transport: client connected %s", ownerID)

	framed := r.URL.Query().Get("reply_audio") == "1"
	duplex := framed && r.URL.Query().Get("duplex") == "1"
	hello := Envelope{Type: FrameHello}
	if framed {
		features := map[string]int{"reply_audio": 1}
		if duplex {
			features["duplex"] = 1
		}
		hello.Data = features
	}
	if err := writeEnvelope(ctx, conn, hello); err != nil {
		log.Printf("transport: send hello: %v", err)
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

	v.framed = framed
	v.duplex = duplex
	s.checkController(ownerID)
	s.transitions.Lock()
	snapshot := s.snapshot(ctx, ownerID)
	// An HTTP review edit can arrive as soon as the peer sees the snapshot,
	// before Write returns. Subscribe first, keeping notifications behind
	// the snapshot on this connection only.
	v.writeMu.Lock()
	s.register(v)
	defer s.unregister(ownerID)
	err = writeEnvelope(ctx, conn, Envelope{Type: FrameSessionSnapshot, Data: snapshot})
	v.writeMu.Unlock()
	if err != nil {
		s.transitions.Unlock()
		log.Printf("transport: send snapshot: %v", err)
		return
	}
	if snapshot.Status == StatusActive && snapshot.Control {
		v.sessionID = snapshot.SessionID
	}
	s.transitions.Unlock()
	defer v.disconnect()

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			cancel() // revoke control before logging or releasing other resources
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

// A reconnect can reach the new handler before the old reader observes EOF.
// Allow the reader to observe either a pong or a disconnect before deciding
// ownership. A slow peer keeps control; a timeout never transfers it.
func (s *Server) checkController(requester string) {
	s.mu.Lock()
	owner := s.controller
	s.mu.Unlock()
	if owner == nil || owner.id == requester || owner.ctx.Err() != nil {
		return
	}
	s.clientsMu.Lock()
	peer := s.clients[owner.id]
	s.clientsMu.Unlock()
	if peer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(owner.ctx, 50*time.Millisecond)
	defer cancel()
	if err := peer.conn.Ping(ctx); err != nil {
		// Only the owning reader can revoke control. Wait for its cancellation
		// if the socket closed before the read loop returned.
		<-ctx.Done()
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
func (s *Conversation) broadcast(ctx context.Context, typ FrameType, status any, exclude string) {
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
	s.recoverLostOpening()
	s.recoverSpeech()
	messages := s.messages(sessionID)
	practice := s.store.ActivePracticeConfig()
	if status == StatusIdle && sessionID != "" {
		practice, _, _ = s.store.SessionPracticeConfig(sessionID)
	}
	snapshot := SessionSnapshotData{PlaybackMode: s.store.ActivePlaybackMode(), Opening: s.store.ActiveOpening(), Status: status, SessionID: sessionID, Control: control, Messages: messages, PracticeConfig: practice}
	if status == StatusActive {
		snapshot.Reply = s.replySnapshot(sessionID)
	}
	if s.closing != nil {
		snapshot.Finalization = s.closing.progress()
	} else if status == StatusIdle && sessionID != "" {
		snapshot.Finalization, _ = s.store.Finalization(sessionID)
		snapshot.PlaybackMode, _ = s.store.PlaybackMode(sessionID)
		snapshot.Opening, _ = s.store.SessionOpening(sessionID)
	}
	if snapshot.Opening != nil && snapshot.Opening.SingleQuestion {
		snapshot.Retake, _ = s.store.SessionRetake(sessionID)
	}
	return snapshot
}

func (s *Server) messages(sessionID string) []SnapshotMessage {
	if sessionID == "" {
		return []SnapshotMessage{}
	}
	stored, err := s.store.Messages(sessionID)
	if err != nil {
		log.Printf("transport: snapshot messages: %v", err)
	}
	return snapshotMessages(stored)
}

func snapshotMessages(stored []storage.Message) []SnapshotMessage {
	messages := make([]SnapshotMessage, 0, len(stored))
	for _, m := range stored {
		messages = append(messages, SnapshotMessage{Role: m.Role, Text: m.Content})
	}
	return messages
}

// handleFrame routes a single control/event frame.
func (s *Server) handleFrame(ctx context.Context, v *voicePipeline, env Envelope) {
	switch env.Type {
	case FrameProviderCheck:
		s.handleProviderCheck(ctx, v, env)
	case FrameSessionStart, FrameSessionRetake:
		s.checkController(v.ownerID)
		s.transitions.Lock()
		defer s.transitions.Unlock()
		if env.Type == FrameSessionRetake && (s.closing != nil || s.activeSessionID() != "") {
			v.rejectRetake(ctx, errors.New("已有进行中或收尾中的会话，请结束本场后再重练。"))
			return
		}
		if s.closing != nil {
			_ = v.writeEnv(ctx, Envelope{Type: FrameSessionStatus, Data: s.closingStatus()})
			return
		}
		payload, _ := env.Data.(map[string]any)
		if _, retry := payload["retry_opening"]; env.Type == FrameSessionStart && retry {
			v.retryOpening(ctx, payload)
			return
		}
		s.recoverLostOpening()
		wasController := v.canWrite()
		hadActive := s.Conversation.activeSessionID() != ""
		// Repeated starts and control transfers refer to the existing session.
		// Only a new session can consume the page's next practice selection.
		var practice *storage.PracticeConfig
		var mode string
		var retake *storage.RetakeRequest
		if env.Type == FrameSessionRetake {
			var err error
			retake, mode, err = parseRetake(payload)
			if err != nil {
				v.rejectRetake(ctx, err)
				return
			}
		} else if !hadActive {
			if value, ok := payload["opening_mode"]; ok {
				mode, _ = value.(string)
				if mode != "text" && mode != "voice" {
					v.fail(ctx, "", errors.New("开场方式无效。"))
					return
				}
			}
			var err error
			practice, err = s.practiceForStart(env)
			if err == nil && mode != "" {
				if practice == nil {
					err = errors.New("请先选择练习配置。")
				} else if !openingFits(*practice) {
					v.budgetError(ctx, "", openingTooLong)
					return
				}
			}
			if err != nil {
				v.fail(ctx, v.sessionID, err)
				return
			}
		}
		claim, err := s.start(ctx, v.ownerID, practice, mode, retake)
		if err != nil {
			if retake != nil {
				switch err {
				case storage.ErrRetakeQuestion, storage.ErrRetakeReport, storage.ErrRetakeRubric, storage.ErrRetakeDuplicate:
				default:
					err = errors.New("未能开始重练，请检查历史记录和本机存储。")
				}
				v.rejectRetake(ctx, err)
				return
			}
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
		status := v.activeStatus()
		status.Control = claim.Control
		_ = v.writeEnv(ctx, Envelope{Type: FrameSessionStatus, Data: status})
		if claim.Control {
			if hadActive && !wasController {
				// A read-only page recovered an active session: refresh its transcript.
				_ = v.writeEnv(ctx, Envelope{Type: FrameSessionSnapshot, Data: s.snapshot(ctx, v.ownerID)})
			}
			status.Control = false
			s.broadcast(ctx, FrameSessionStatus, status, v.ownerID)
			if !hadActive && mode != "" && (retake == nil || mode == "voice") {
				v.beginOpening(ctx, status.Opening)
			}
		}
	case "reply.displayed":
		v.displayed(ctx, env)
	case FrameCaptureStop:
		data, _ := env.Data.(map[string]any)
		if v.duplex && v.canWrite() && data["session_id"] == v.sessionID {
			v.dropCandidate()
		}
	case FrameAudioPlayback, FrameAudioResume, FrameAudioProgress:
		s.transitions.Lock()
		v.audioControl(ctx, env)
		s.transitions.Unlock()
	case FrameOpeningPlayback:
		s.transitions.Lock()
		v.playbackResult(env)
		s.transitions.Unlock()
	case FrameSessionEnd:
		s.handleEnd(ctx, v, env)
	case FrameScoreRetry, FrameScoreRerun:
		s.handleScoring(ctx, v, env)
	case FrameChatSend:
		s.handleChat(ctx, v, env)
	default:
		_ = v.writeEnv(ctx, Envelope{
			Type: FrameError,
			Data: ErrorPayload{Message: "unknown frame type: " + string(env.Type)},
		})
	}
}

func (s *Server) practiceForStart(env Envelope) (*storage.PracticeConfig, error) {
	payload, _ := env.Data.(map[string]any)
	value, selected := payload["practice_config_id"]
	id := storage.DefaultPracticeID
	if selected {
		var valid bool
		id, valid = value.(string)
		if !valid || id == "" {
			return nil, errors.New("请选择有效的练习配置。")
		}
	}
	p, ok, err := s.store.PracticeConfig(id)
	if err != nil {
		return nil, errors.New("无法读取练习配置，请重试。")
	}
	if !ok && !selected {
		// Legacy callers using a store without an imported practice.
		return nil, nil
	}
	if !ok {
		return nil, errors.New("所选练习配置不存在，请重新选择。")
	}
	return &p, nil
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
		_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{Message: "当前无法发言，请先完成开场或重试。"}})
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

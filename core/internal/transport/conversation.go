package transport

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// controller is the one live connection allowed to write to the active
// session. Its context is derived from that connection's request context, so
// losing the connection or transferring control invalidates the old owner.
type controller struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
}

// claimResult reports the session a start request resolved to and whether the
// requesting connection became its controller.
type claimResult struct {
	SessionID string
	Control   bool
}

// Conversation coordinates the single active session across connections and
// provider reloads. Transitions and commits share one lock, so an old result
// cannot pass a check, get suspended, then write to a different session.
type Conversation struct {
	mu       sync.Mutex
	sess     *session.Session
	store    *storage.Store
	lifetime context.Context
	cancel   context.CancelFunc
	// transitions orders the input queue, state changes and their notifications.
	// Provider calls run outside it. mu guards commits racing with cancellation.
	resumeOnce       sync.Once
	transitions      sync.Mutex
	scoring          map[string]context.CancelFunc
	manualScoring    atomic.Pointer[scoringService]
	pending          []*input
	closing          *finalization
	clientsMu        sync.Mutex
	clients          map[string]*voicePipeline
	openingTask      *openingTask
	stopReply        context.CancelFunc
	controller       *controller
	nextPlaybackMode string
	speech           *replySpeech
}

// NewConversation binds the restored model context to its persistent store.
func NewConversation(sess *session.Session, store *storage.Store) *Conversation {
	c := &Conversation{nextPlaybackMode: "whole", sess: sess, store: store, clients: make(map[string]*voicePipeline)}
	c.lifetime, c.cancel = context.WithCancel(context.Background())
	return c
}

// SetPlaybackMode also reaches connections opened before a config reload.
func (c *Conversation) SetPlaybackMode(mode string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextPlaybackMode = "whole"
	if mode == "sentence" {
		c.nextPlaybackMode = mode
	}
}

func (c *Conversation) reset() {
	c.cancel()
	c.lifetime, c.cancel = context.WithCancel(context.Background())
	c.sess.Reset()
	c.pending = nil
	c.closing = nil
	c.stopReply = nil
	c.speech = nil
}

func (c *Conversation) setController(ctx context.Context, ownerID string) {
	if c.controller != nil {
		if c.controller.id == ownerID && c.controller.ctx.Err() == nil {
			return
		}
		c.controller.cancel()
	}
	ownerCtx, cancel := context.WithCancel(ctx)
	c.controller = &controller{id: ownerID, ctx: ownerCtx, cancel: cancel}
}

func (c *Conversation) release(ownerID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseLocked(ownerID)
}

func (c *Conversation) releaseLocked(ownerID string) {
	if c.controller != nil && c.controller.id == ownerID {
		c.controller.cancel()
		c.controller = nil
	}
}

func (c *Conversation) activeSessionID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.store.SessionID()
}

// isController reports whether ownerID currently holds write control.
func (c *Conversation) isController(ownerID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.controller != nil && c.controller.id == ownerID && c.controller.ctx.Err() == nil && c.store.SessionID() != ""
}

// attach restores state for a new connection. If an active session has no live
// controller (after a disconnect or Core restart), this connection recovers it.
func (c *Conversation) attach(ctx context.Context, ownerID string) (status, id string, control bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id = c.store.SessionID()
	if c.closing != nil {
		return StatusFinalizing, id, false
	}
	if id == "" {
		endedID, err := c.store.LatestEndedSessionID()
		if err != nil {
			return StatusIdle, "", false
		}
		return StatusIdle, endedID, false
	}
	if c.controller == nil || c.controller.ctx.Err() != nil {
		c.setController(ctx, ownerID)
	}
	return StatusActive, id, c.controller.id == ownerID && c.controller.ctx.Err() == nil
}

// start creates one session when idle, returns the original session for the
// controller, or reports the active session as occupied to another connection.
func (c *Conversation) start(ctx context.Context, ownerID string, practice *storage.PracticeConfig, mode string, retake *storage.RetakeRequest) (claimResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.store.SessionID()
	if id == "" {
		var err error
		if retake != nil {
			id, err = c.store.StartRetake(*retake, mode, c.nextPlaybackMode)
		} else {
			if practice == nil {
				practice = &storage.PracticeConfig{}
			}
			id, err = c.store.StartPractice(*practice, mode, c.nextPlaybackMode)
		}
		if err != nil {
			return claimResult{}, err
		}
		c.reset()
		if retake != nil {
			c.sess.AddMessage("assistant", c.store.ActiveOpening().Question)
		}
		c.setController(ctx, ownerID)
		return claimResult{SessionID: id, Control: true}, nil
	}
	if c.controller != nil && c.controller.ctx.Err() == nil && c.controller.id != ownerID {
		return claimResult{SessionID: id, Control: false}, nil
	}
	c.setController(ctx, ownerID)
	return claimResult{SessionID: id, Control: true}, nil
}

// commit persists before changing the context sent to the next model call.
// Only a user message can start a reply, and its context is frozen here.
func (c *Conversation) commit(ctx context.Context, in *input, role, text string, spans []interview.Span) (session.Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return session.Context{}, err
	}
	id := in.sessionID
	if id == "" || id != c.store.SessionID() {
		return session.Context{}, context.Canceled
	}
	turn := storage.Turn{Role: role, Text: text, Source: in.origin, Recording: in.recording}
	if role == "assistant" {
		turn = storage.Turn{Role: role, Text: text, Source: "interviewer", Spans: spans}
	}
	mid, err := c.store.SaveTurn(id, turn, in.mid)
	if err != nil {
		return session.Context{}, err
	}
	if role == "assistant" && in.source.display.input == in {
		in.source.display = displayedReply{}
	}
	c.sess.AddMessage(role, text)
	if role == "user" {
		in.mid = mid
		return c.sess.BuildContext(), nil
	}
	return session.Context{}, nil
}

// input reserves a position at speech onset (or when a text frame arrives).
// ASR may run in parallel. Only publishing the user's words waits for the
// previous input, never for the previous LLM or audio stream.
type input struct {
	trace       baselineInput
	recording   *audio.Recording
	mid         int64
	origin      string
	sessionID   string
	lifetime    context.Context
	source      *voicePipeline
	kind        FrameType
	text        string
	asrErr      error
	ready       bool
	missing     string
	reply       context.Context
	cancelReply context.CancelFunc
	textOnly    bool
}

// The page may reconnect as soon as it sees a provider error. Attempt to
// persist the gap first, whether live publishing or finalization owns it.
// Further progress and save retries must not invalidate a later recheck.
func (in *input) reportASRFailure() {
	if in.asrErr != nil {
		in.source.providerFailure(in.lifetime, in.sessionID, "asr", in.asrErr)
		in.asrErr = nil
	}
}

func (c *Conversation) accept(v *voicePipeline, kind FrameType) *input {
	c.transitions.Lock()
	defer c.transitions.Unlock()
	if o := c.store.ActiveOpening(); o != nil && o.Text == "failed" {
		return nil
	}
	if !v.canWrite() {
		return nil
	}
	v.skipOpening(true)
	id := v.sessionID
	c.mu.Lock()
	defer c.mu.Unlock()
	if id == "" || id != c.store.SessionID() || c.closing != nil {
		return nil
	}
	if c.stopReply != nil {
		c.stopReply()
	}
	c.discardSpeech()
	reply, cancel := context.WithCancel(c.lifetime)
	in := &input{
		sessionID: id, lifetime: c.lifetime,
		source: v, kind: kind,
		reply: reply, cancelReply: cancel,
	}
	in.origin = "text"
	if kind == FrameAsrResult {
		in.origin = "voice"
	}
	c.pending = append(c.pending, in)
	c.stopReply = cancel
	return in
}

// resolve records results as they arrive, but publishes only the ready prefix.
// At end the remaining tail belongs to finalization, even after a reconnect.
func (c *Conversation) resolve(in *input, text string, err error, recording *audio.Recording) {
	received := time.Now()
	c.transitions.Lock()
	defer c.transitions.Unlock()
	if in.lifetime.Err() != nil || in.ready {
		return
	}
	if c.closing != nil && !received.Before(c.closing.deadline) {
		c.closing.expire()
		return
	}
	in.text, in.ready = text, true
	in.recording = recording
	if err == context.Canceled {
		in.missing = "disconnected"
	} else if err != nil {
		in.missing = "recognition_failed"
		in.asrErr = err
	} else if in.kind == FrameAsrResult && strings.TrimSpace(text) == "" {
		in.missing = "empty_transcript"
	}
	if c.closing != nil {
		c.closing.advance()
		return
	}
	for len(c.pending) > 0 && c.pending[0].ready {
		next := c.pending[0]
		c.pending[0] = nil
		c.pending = c.pending[1:]
		if next.missing != "" {
			if err := c.store.RecordGap(next.missing); err != nil {
				next.source.fail(next.lifetime, next.sessionID, errors.New("暂时无法保存缺失原因，请检查本机存储。"))
			}
			next.reportASRFailure()
			if next.missing == "empty_transcript" {
				_ = next.source.writeEnv(next.lifetime, Envelope{Type: FrameError, Data: ErrorPayload{Kind: "empty_transcript", SessionID: next.sessionID, Message: "未识别到文字，请重新作答。"}})
			}
			continue
		}
		next.source.publish(next)
	}
}

package transport

import (
	"context"

	"encoding/json"
	"errors"
	"log"
	"sync/atomic"
	"unicode/utf8"

	"github.com/Tao31415/ainterview/core/internal/model"
)

var nextReplyID atomic.Uint32

type ReplyRef struct {
	SessionID string `json:"session_id"`
	ReplyID   uint32 `json:"reply_id,omitempty"`
}

type ReplyState struct {
	ReplyRef
	Result       string `json:"result"`
	SegmentIndex int    `json:"segment_index"`
	TextLength   int    `json:"text_length"`
	Confirmed    int    `json:"confirmed"`
	ResumeFrom   int    `json:"resume_from,omitempty"`
	Attempt      int    `json:"attempt"`
	Fallback     bool   `json:"fallback,omitempty"`
	Partial      string `json:"partial,omitempty"`
}

// Conversation.transitions protects the one active reply. Generation only
// appends text and wakes a single consumer. Neither model call holds the lock.
// The high-water marks have distinct meanings: a segment may have started
// sending bytes, finished sending, or actually drained on the control page.
type replySpeech struct {
	ReplyState
	owner              string
	sentence           bool
	segments           []string
	window             *playbackWindow
	claimed, batchSize int
	full               string
	generated          bool
	started            int
	delivered          int
	sent               int
	wake               chan struct{}
	stop               context.CancelFunc
}

func (v *voicePipeline) beginSpeech(in *input, id uint32, sentence bool) *replySpeech {
	v.transitions.Lock()
	defer v.transitions.Unlock()
	if in.reply.Err() != nil || !v.isController(v.ownerID) {
		return nil
	}
	ctx, cancel := context.WithCancel(in.reply)
	r := &replySpeech{
		ReplyState: ReplyState{ReplyRef: ReplyRef{in.sessionID, id}, Result: "sending", Attempt: 1},
		sentence:   sentence, owner: v.ownerID, stop: cancel, wake: make(chan struct{}, 1),
	}
	r.resetWindow(v.duplex)
	v.speech = r
	v.saveNotice(r.SessionID, "restart", "")
	go v.playSegments(ctx, r)
	return r
}

func (v *voicePipeline) enqueue(r *replySpeech, parts []string, full string, done bool) {
	if len(parts) == 0 && !done {
		return
	}
	v.transitions.Lock()
	defer v.transitions.Unlock()
	if v.speech != r || r.Result != "sending" {
		return
	}
	r.appendParts(parts)
	if done {
		r.generated = true
		r.full = full
	}
	r.signal()
}

// Only the consumer advances sent. The first failure must wait for a complete,
// committed response before a whole-reply fallback is even possible.
func (v *voicePipeline) playSegments(ctx context.Context, r *replySpeech) {
	var failure error
	for {
		v.transitions.Lock()
		if ctx.Err() != nil || v.speech != r || r.Result != "sending" {
			v.transitions.Unlock()
			return
		}
		if !r.generated && (failure != nil || r.sent == len(r.segments)) {
			v.transitions.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-r.wake:
			}
			continue
		}
		if failure != nil && r.started == 0 && r.sentence && !r.Fallback {
			r.Fallback = true
			r.segments = []string{r.full}
			failure = nil
		}
		if failure != nil || r.sent == len(r.segments) {
			v.finishSpeech(ctx, r, failure)
			v.transitions.Unlock()
			return
		}
		index := r.sent + 1
		limited := r.window != nil
		v.transitions.Unlock()
		if limited {
			if err := v.waitForCredit(ctx, r, 0); err != nil {
				return
			}
		}
		v.transitions.Lock()
		if v.speech != r || ctx.Err() != nil {
			v.transitions.Unlock()
			return
		}
		r.claimed = index
		text := r.segments[index-1]
		v.transitions.Unlock()

		emitted := false
		failure = v.synthesize(ctx, text, func(ctx context.Context, chunk []byte) error {
			return v.writeSegment(ctx, r, index, chunk, limited, &emitted)
		})
		if ctx.Err() != nil {
			return
		}
		if failure == nil && !emitted {
			failure = errors.New("no audio")
		}
		if failure == nil {
			v.transitions.Lock()
			if v.speech != r || ctx.Err() != nil {
				v.transitions.Unlock()
				return
			}
			r.sent = index
			if r.window != nil {
				r.window.ends = append(r.window.ends, r.window.written)
			}
			r.SegmentIndex = index
			r.TextLength = utf8.RuneCountInString(text)
			err := v.writeEnv(ctx, Envelope{Type: FrameSegmentEnd, Data: r.ReplyState})
			v.transitions.Unlock()
			if err != nil {
				return
			}
		}
	}
}

func (v *voicePipeline) finishSpeech(ctx context.Context, r *replySpeech, failure error) {
	if failure == nil && r.sent == 0 {
		r.Result = "failed"
		v.replyFailure(ctx, r.SessionID, r.ReplyID, "tts", errors.New("no speakable text"))
	} else if failure != nil {
		r.SegmentIndex = r.sent + 1
		r.TextLength = utf8.RuneCountInString(r.segments[r.sent])
		switch {
		case r.started > r.sent:
			r.Result = "unknown"
		case r.sent == 0:
			r.Result = "failed"
		default:
			r.Result = "waiting"
		}
		v.replyFailure(ctx, r.SessionID, r.ReplyID, "tts", failure)
	} else {
		r.Result = "sent"
	}
	v.updatePlayback(r)
	_ = v.writeEnv(ctx, Envelope{Type: FrameReplyEnd, Data: r.ReplyState})
	r.stop()
}

func (v *voicePipeline) replyFailure(ctx context.Context, id string, reply uint32, kind string, err error) {
	_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{SessionID: id, ReplyID: reply, Kind: kind, Message: model.FailureMessage(err)}})
}

// A failed LLM stream is never a complete assistant message. Preserve the
// visible fragment separately so it cannot become context or scoring input.
func (v *voicePipeline) abortSpeech(ctx context.Context, r *replySpeech, partial string) {
	if r == nil {
		return
	}
	v.transitions.Lock()
	defer v.transitions.Unlock()
	if v.speech != r || ctx.Err() != nil {
		return
	}
	r.stop()
	r.Result = "incomplete"
	r.Partial = partial
	v.saveNotice(r.SessionID, r.Result, partial)
	_ = v.writeEnv(ctx, Envelope{Type: FrameReplyEnd, Data: r.ReplyState})
}

func (v *voicePipeline) updatePlayback(r *replySpeech) {
	if r.Confirmed != r.sent {
		return
	}
	switch r.Result {
	case "waiting":
		r.Result = "resumable"
		r.ResumeFrom = r.sent + 1
	case "sent":
		r.Result = "ready"
		v.saveNotice(r.SessionID, "", "")
	}
}

func (v *voicePipeline) audioControl(ctx context.Context, env Envelope) {
	r := v.speech
	if r == nil || !v.framed || !v.canWrite() {
		return
	}
	data, _ := env.Data.(map[string]any)
	if data["session_id"] != r.SessionID || data["reply_id"] != float64(r.ReplyID) {
		return
	}
	if env.Type == FrameAudioResume {
		if r.Result != "resumable" || data["resume_from"] != float64(r.ResumeFrom) ||
			data["attempt"] != float64(r.Attempt) || r.ResumeFrom != r.Confirmed+1 || r.started != r.Confirmed {
			return
		}
		r.Result = "sending"
		r.ResumeFrom = 0
		r.Attempt++
		r.resetWindow(v.duplex)
		r.owner = v.ownerID
		run, cancel := context.WithCancel(v.lifetime)
		v.stopReply = cancel
		v.respCancel = cancel
		r.stop = cancel
		_ = v.writeEnv(ctx, Envelope{Type: FrameReplyStatus, Data: r.ReplyState})
		go v.playSegments(run, r)
		return
	}
	if r.owner != v.ownerID || (r.Result != "sending" && r.Result != "sent" && r.Result != "waiting") {
		return
	}
	if env.Type == FrameAudioProgress {
		if v.duplex {
			r.progress(data)
		}
		return
	}
	if data["segment_index"] != float64(r.Confirmed+1) {
		return
	}
	before := r.Result
	switch data["result"] {
	case "ready":
		if r.Confirmed >= r.sent {
			return
		}
		r.Confirmed++
		if w := r.window; w != nil {
			w.played = max(w.played, w.ends[0])
			w.ends = w.ends[1:]
			r.signal()
		}
		v.updatePlayback(r)
	case "unknown":
		if r.Confirmed >= r.started {
			return
		}
		r.stop()
		r.Result = "unknown"
	default:
		return
	}
	if before != r.Result {
		_ = v.writeEnv(ctx, Envelope{Type: FrameReplyStatus, Data: r.ReplyState})
	}
}

func (c *Conversation) discardSpeech() {
	if c.speech != nil {
		c.speech.stop()
		c.speech = nil
	}
	if id := c.store.SessionID(); id != "" {
		c.saveNotice(id, "", "")
	}
}

// Called under transitions, including on a handshake that beats the prior
// socket's cleanup. An established safe resume point survives a reconnect.
// Loss of an acknowledgement can never create such a point.
func (c *Conversation) recoverSpeech() {
	r := c.speech
	if r == nil || c.isController(r.owner) {
		return
	}
	r.stop()
	switch r.Result {
	case "sending", "sent", "waiting":
		r.Result = "disconnected"
		switch {
		case r.started > r.Confirmed:
			r.Result = "unknown"
		case r.generated && r.Confirmed > 0 && r.Confirmed < len(r.segments):
			// The previous owner saw this entire prefix. No byte from the
			// pending suffix has crossed the connection.
			r.Result = "resumable"
			r.ResumeFrom = r.Confirmed + 1
		case r.generated && r.Confirmed > 0 && r.Confirmed == len(r.segments):
			r.Result = "ready"
			c.saveNotice(r.SessionID, "", "")
		}
	}
}

func (c *Conversation) saveNotice(id, result, partial string) {
	notice := ""
	if result != "" {
		raw, _ := json.Marshal(ReplyState{Result: result, Partial: partial})
		notice = string(raw)
	}
	if err := c.store.SaveReplyNotice(id, notice); err != nil {
		log.Printf("transport: save reply notice: %v", err)
	}
}

func (c *Conversation) replySnapshot(id string) *ReplyState {
	if c.speech != nil {
		state := c.speech.ReplyState
		return &state
	}
	value, err := c.store.ReplyNotice(id)
	if err != nil || value == "" {
		return nil
	}
	var state ReplyState
	if json.Unmarshal([]byte(value), &state) != nil {
		return nil
	}
	state.SessionID = id
	return &state
}

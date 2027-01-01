package transport

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// openingTask belongs to one connection and session. Only transitions may
// install, invalidate or publish it, including after a provider reload.
type openingTask struct {
	ctx     context.Context
	cancel  context.CancelFunc
	id      string
	owner   *voicePipeline
	sent    bool
	audible atomic.Bool
}

const openingTooLong = "开场提示超过 8,192 个字符，请精简角色、评分维度或题目库后重新开始。"

func openingFits(p storage.PracticeConfig) bool {
	return utf8.RuneCountInString(openingPrompt(p)) <= session.InputLimit
}

func openingPrompt(p storage.PracticeConfig) string {
	directive := "Choose an opening question appropriate to the interviewer role and scoring rubric."
	for _, q := range p.QuestionBank {
		if topic := strings.TrimSpace(q); topic != "" {
			directive = "Rephrase the following first question naturally, keeping its topic: " + topic
			break
		}
	}
	suffix := "\nOpen this interview now. Ask exactly one question in character, without an answer or evaluation. " + directive
	marked := p.Constraint().SystemPrompt() + suffix
	if utf8.RuneCountInString(marked) > session.InputLimit {
		return p.Constraint().PlainPrompt() + suffix
	}
	return marked
}

func (v *voicePipeline) beginOpening(parent context.Context, o *storage.Opening) {
	ctx, cancel := context.WithCancel(parent)
	task := &openingTask{ctx: ctx, cancel: cancel, id: v.sessionID, owner: v}
	v.openingTask = task
	if o.Text == "pending" {
		go task.generate(openingPrompt(*v.store.ActivePracticeConfig()))
	} else {
		go task.speak(o.Question, o.PlaybackID)
	}
}

func (t *openingTask) generate(system string) {
	v := t.owner
	var text strings.Builder
	var markers interview.Markers
	err := v.llm.StreamChat(t.ctx, system, nil, func(delta string) error {
		if err := t.ctx.Err(); err != nil {
			return err
		}
		text.WriteString(markers.Push(delta, false))
		return nil
	})
	v.transitions.Lock()
	defer v.transitions.Unlock()
	if !t.current() {
		return
	}
	o := v.store.ActiveOpening()
	text.WriteString(markers.Push("", true))
	question := strings.TrimSpace(text.String())
	switch {
	case err != nil:
		o.Text, o.Message = "failed", model.FailureMessage(err)
	case question == "":
		err = model.ErrEmptyReply
		o.Text, o.Message = "failed", "模型未返回首题，请重试开场。"
	default:
		o.Text, o.Question = "ready", question
		if o.Audio == "idle" {
			queuePlayback(o)
		}
	}
	spans := markers.Spans(text.String(), true)
	trim := utf8.RuneCountInString(text.String()) - utf8.RuneCountInString(strings.TrimLeftFunc(text.String(), unicode.IsSpace))
	for i := range spans {
		spans[i].Start = max(0, spans[i].Start-trim)
		spans[i].End = min(utf8.RuneCountInString(question), spans[i].End-trim)
	}
	if err := v.store.SaveOpeningSpans(t.id, *o, spans); err != nil {
		v.stopOpening()
		v.notifyOpening()
		return
	}
	if o.Text == "ready" {
		v.mu.Lock()
		v.sess.AddMessage("assistant", question)
		v.mu.Unlock()
	}
	v.notifyOpening()
	if err != nil {
		// The opening state is shared and persisted. A provider failure
		// belongs only to the live connection that requested the question.
		v.providerFailure(t.ctx, t.id, "llm", err)
	}
	if o.Audio == "pending" {
		go t.speak(question, o.PlaybackID)
		return
	}
	v.stopOpening()
}

func (t *openingTask) current() bool {
	v := t.owner
	return v.openingTask == t && t.ctx.Err() == nil && v.store.SessionID() == t.id && v.isController(v.ownerID)
}

func (c *Conversation) stopOpening() {
	if c.openingTask != nil {
		c.openingTask.cancel()
		c.openingTask = nil
	}
}

func (v *voicePipeline) activeStatus() SessionStatus {
	status := SessionStatus{PlaybackMode: v.store.ActivePlaybackMode(), Opening: v.store.ActiveOpening(), Status: StatusActive, SessionID: v.store.SessionID(), Control: true, PracticeConfig: v.store.ActivePracticeConfig()}
	if status.Opening != nil && status.Opening.SingleQuestion {
		status.Retake, _ = v.store.SessionRetake(status.SessionID)
	}
	return status
}

func (v *voicePipeline) notifyOpening() {
	status := v.activeStatus()
	_ = v.writeEnv(v.lifetime, Envelope{Type: FrameSessionStatus, Data: status})
	status.Control = false
	v.broadcast(v.lifetime, FrameSessionStatus, status, v.ownerID)
}

// Input gating is enforced here too, even for a stale page that still sends audio.
func (c *Conversation) openingBlocked() bool {
	c.transitions.Lock()
	defer c.transitions.Unlock()
	o := c.store.ActiveOpening()
	return o != nil && o.Text == "failed"
}

// A retry never goes through the create-or-claim path. The attempt number
// prevents a delayed second click from retrying a newer failure.
func (v *voicePipeline) retryOpening(ctx context.Context, payload map[string]any) {
	id, _ := payload["session_id"].(string)
	if id == "" || id != v.sessionID || !v.canWrite() {
		v.readOnlyError(ctx, "请在本场控制页重试开场。")
		return
	}
	o := v.store.ActiveOpening()
	stage, _ := payload["retry_opening"].(string)
	attempt, _ := payload["opening_attempt"].(float64)
	allowed := o != nil && !o.RetryClosed && float64(o.Attempt) == attempt &&
		((stage == "text" && o.Text == "failed") || (stage == "audio" && o.Text == "ready" && o.Audio == "failed"))
	if !allowed || v.openingTask != nil {
		_ = v.writeEnv(ctx, Envelope{Type: FrameSessionStatus, Data: v.activeStatus()})
		return
	}
	// A pre-upgrade session may have an oversized, immutable practice.
	if stage == "text" && !openingFits(*v.store.ActivePracticeConfig()) {
		v.budgetError(ctx, id, "本场开场提示过长，请结束本场，精简练习配置后重新开始。")
		return
	}
	o.Attempt++
	o.Message = ""
	if stage == "text" {
		o.Text = "pending"
		if payload["opening_mode"] == "text" {
			o.Audio = "skipped"
		}
	} else {
		queuePlayback(o)
	}
	if err := v.store.SaveOpening(id, *o); err != nil {
		v.notifyOpening()
		return
	}
	v.notifyOpening()
	v.beginOpening(ctx, o)
}

// Under transitions: a deliberate interruption is terminal, even if speech
// recognition later fails. A lost connection instead leaves a retry.
func (v *voicePipeline) skipOpening(answering bool) {
	o := v.store.ActiveOpening()
	if o == nil || o.RetryClosed || (o.Text != "pending" && o.Audio != "pending" && !(answering && o.Audio == "failed")) {
		return
	}
	v.stopOpening()
	if o.Text == "pending" {
		o.Text = "skipped"
	}
	if o.Audio == "failed" {
		o.RetryClosed = true
		o.Message = ""
	} else {
		o.Audio, o.Message = "skipped", ""
	}
	// On a failed write the store exposes the recoverable state instead.
	_ = v.store.SaveOpening(v.store.SessionID(), *o)
	if answering {
		v.notifyOpening()
	}
}

// A new handshake can win the race against the old handler's cleanup.
func (c *Conversation) recoverLostOpening() {
	t := c.openingTask
	if t == nil || t.current() {
		return
	}
	c.stopOpening()
	if c.store.SessionID() != t.id {
		return
	}
	o := c.store.ActiveOpening()
	o.Interrupt()
	_ = c.store.SaveOpening(t.id, *o)
	status := t.owner.activeStatus()
	status.Control = false
	c.broadcast(c.lifetime, FrameSessionStatus, status, t.owner.ownerID)
}

func queuePlayback(o *storage.Opening) {
	o.Audio = "pending"
	o.PlaybackID = strconv.Itoa(o.Attempt)
}

// The final binary write is not a playback acknowledgement. The control page
// must drain its decoder and audio queue before reporting success.
func (t *openingTask) speak(question, playbackID string) {
	v := t.owner
	wrote := false
	err := v.synthesize(t.ctx, question, func(ctx context.Context, data []byte) error {
		if len(data) > 0 {
			wrote = true
		}
		if err := v.writeBinary(ctx, data); err != nil {
			return err
		}
		if wrote {
			t.audible.Store(true)
		}
		return nil
	})
	v.transitions.Lock()
	defer v.transitions.Unlock()
	if !t.current() {
		return
	}
	if err == nil && !wrote {
		err = model.ErrExpectedPCM
	}
	if err != nil {
		v.finishPlayback("failed", "语音合成失败。"+model.FailureMessage(err))
		// finishPlayback cancels the opening task. The session is still
		// active, and only the caller should invalidate its provider check.
		v.providerFailure(v.lifetime, t.id, "tts", err)
		return
	}
	data := map[string]string{"session_id": t.id, "playback_id": playbackID}
	if err := v.writeEnv(t.ctx, Envelope{Type: FrameOpeningAudioEnd, Data: data}); err != nil {
		v.finishPlayback("failed", "音频发送中断，请重试播报。")
		return
	}
	t.sent = true
}

func (v *voicePipeline) playbackResult(env Envelope) {
	data, _ := env.Data.(map[string]any)
	t := v.openingTask
	if t == nil || t.owner != v || !t.current() || data["session_id"] != t.id {
		return
	}
	o := v.store.ActiveOpening()
	if o.Audio != "pending" || data["playback_id"] != o.PlaybackID {
		return
	}
	switch data["result"] {
	case "ready":
		if t.sent {
			v.finishPlayback("ready", "")
		}
	case "failed":
		v.finishPlayback("failed", "浏览器播放失败，请检查播放权限或重试播报。")
	}
}

func (v *voicePipeline) finishPlayback(state, message string) {
	v.stopOpening()
	o := v.store.ActiveOpening()
	o.Audio, o.Message = state, message
	_ = v.store.SaveOpening(v.store.SessionID(), *o)
	v.notifyOpening()
}

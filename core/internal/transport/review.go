package transport

import (
	"context"
	"encoding/json"
	"strings"
)

// The page reports only a code point count, never authoritative text. The
// original bytes always come from the current provider reply. Conversation.mu
// serializes display checkpoints with cancellation and the completed turn.
type displayedReply struct {
	session string
	id      uint32
	input   *input
	text    []rune
	shown   int
}

func (v *voicePipeline) recordDelta(in *input, id uint32, text string) {
	if id == 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if in.reply.Err() != nil {
		return
	}
	if v.display.id != id {
		v.display = displayedReply{session: in.sessionID, id: id, input: in}
	}
	v.display.text = append(v.display.text, []rune(text)...)
}

func (v *voicePipeline) displayed(ctx context.Context, env Envelope) {
	var ack struct {
		ReplyRef
		Length int `json:"length"`
	}
	raw, _ := json.Marshal(env.Data)
	if json.Unmarshal(raw, &ack) != nil || ack.ReplyID == 0 || !v.canWrite() {
		return
	}
	v.mu.Lock()
	r := &v.display
	if r.id != ack.ReplyID || r.session != ack.SessionID || r.input.reply.Err() != nil || ack.Length <= r.shown || ack.Length > len(r.text) {
		v.mu.Unlock()
		return
	}
	text := string(r.text[:ack.Length])
	var err error
	if strings.TrimSpace(text) != "" {
		err = v.store.SaveDisplayed(r.session, r.input.mid, text)
	}
	if err == nil {
		r.shown = ack.Length
	}
	v.mu.Unlock()
	if err != nil {
		_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{Kind: "review", SessionID: ack.SessionID, Message: "未能保存中断片段，请检查本机存储。"}})
	}
}

func (c *Conversation) ReviewChanged(id string) {
	c.broadcast(context.Background(), FrameType("review.changed"), SessionRef{SessionID: id}, "")
}

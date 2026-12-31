package transport

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/coder/websocket"
)

type deltaScript func(context.Context, func(string) error) error

func (f deltaScript) StreamChat(ctx context.Context, _ string, _ []model.Message, delta func(string) error) error {
	return f(ctx, delta)
}

type audioScript func(context.Context, string, func([]byte) error) error

func (f audioScript) Synthesize(context.Context, string) ([]byte, error) { panic("expected streaming") }
func (f audioScript) StreamSynthesize(ctx context.Context, text string, chunk func([]byte) error) error {
	return f(ctx, text, chunk)
}

func speechServer(t *testing.T, store *storage.Store, wire, mode string, llm deltaScript, tts audioScript) string {
	t.Helper()
	conv := NewConversation(session.NewSession(0), store)
	conv.SetPlaybackMode(mode)
	s := NewServer(&model.Providers{LLM: llm, TTS: tts, ASR: fakeASR{"new input"}}, conv, interview.Constraint{}, nil, testVADConfig(), 24000)
	srv := httptest.NewServer(http.HandlerFunc(s.Handle))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?reply_audio=1&audio=" + wire
}

type wireReply struct {
	*websocket.Conn
	ReplyRef
	packets  []int
	ends     []int
	done     int
	failures []string
}

func startReply(t *testing.T, url string) *wireReply {
	t.Helper()
	c, _ := dialControl(t, url)
	sendEnvelope(t, c, Envelope{Type: FrameSessionStart})
	id := sessionIDOf(t, expectEvent(t, c, FrameSessionStatus))
	sendEnvelope(t, c, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "question"}})
	data := expectEvent(t, c, FrameChatAccepted).Data.(map[string]any)
	return &wireReply{Conn: c, ReplyRef: ReplyRef{id, uint32(data["reply_id"].(float64))}}
}

func (w *wireReply) until(t *testing.T, want FrameType) ReplyState {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	for {
		typ, data, err := w.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for %s: %v", want, err)
		}
		if typ == websocket.MessageBinary {
			if len(data) <= 8 || binary.BigEndian.Uint32(data) != w.ReplyID {
				t.Fatal("invalid audio header")
			}
			index := int(binary.BigEndian.Uint32(data[4:]))
			if len(w.packets) == 0 || w.packets[len(w.packets)-1] != index {
				w.packets = append(w.packets, index)
			}
			continue
		}
		var frame struct {
			Type FrameType
			Data struct {
				ReplyState
				Kind string
			}
		}
		if err := json.Unmarshal(data, &frame); err != nil || frame.Data.ReplyRef != w.ReplyRef {
			t.Fatalf("wrong reply: %s %v", data, err)
		}
		switch frame.Type {
		case FrameLLMDelta, FrameReplyEnd, FrameReplyStatus:
		case FrameError:
			w.failures = append(w.failures, frame.Data.Kind)
		case FrameLLMEnd:
			w.done++
		case FrameSegmentEnd:
			index := frame.Data.SegmentIndex
			if len(w.packets) == 0 || index != w.packets[len(w.packets)-1] || frame.Data.TextLength == 0 {
				t.Fatal("boundary before audio")
			}
			w.ends = append(w.ends, index)
		default:
			t.Fatalf("unexpected event %s", data)
		}
		if frame.Type == want {
			return frame.Data.ReplyState
		}
	}
}

func (w *wireReply) ack(t *testing.T, index int, result string) {
	t.Helper()
	sendEnvelope(t, w.Conn, Envelope{Type: FrameAudioPlayback, Data: ReplyState{ReplyRef: w.ReplyRef, SegmentIndex: index, Result: result}})
}

func TestReplyStreamsBeforeTailWithoutWaitingForPlayback(t *testing.T) {
	for _, wire := range []string{"opus", "pcm"} {
		t.Run(wire, func(t *testing.T) {
			tail := make(chan struct{})
			llm := func(ctx context.Context, delta func(string) error) error {
				if err := delta("第一句。"); err != nil {
					return err
				}
				select {
				case <-tail:
				case <-ctx.Done():
					return ctx.Err()
				}
				return delta("第二句！没有标点")
			}
			calls := make(chan string, 4)
			tts := func(ctx context.Context, text string, chunk func([]byte) error) error {
				calls <- text
				return chunk(pcmTone(2400, 24000))
			}
			store := newTestStore(t)
			w := startReply(t, speechServer(t, store, wire, "sentence", llm, tts))
			w.until(t, FrameSegmentEnd)
			if w.done != 0 || receive(t, calls) != "第一句。" {
				t.Fatal("first sentence waited for tail")
			}
			close(tail)
			state := w.until(t, FrameReplyEnd)
			if w.done != 1 || state.Result != "sent" || receive(t, calls) != "第二句！" || receive(t, calls) != "没有标点" ||
				!slices.Equal(w.packets, []int{1, 2, 3}) || !slices.Equal(w.ends, w.packets) {
				t.Fatal(w, state)
			}
			w.ack(t, 2, "ready")
			w.ack(t, 1, "ready")
			w.ack(t, 1, "ready")
			w.ack(t, 2, "ready")
			w.ack(t, 3, "ready")
			if got := w.until(t, FrameReplyStatus); got.Result != "ready" || got.Confirmed != 3 {
				t.Fatal(got)
			}
			msgs, err := store.Messages(w.SessionID)
			if err != nil || len(msgs) != 2 || msgs[1].Content != "第一句。第二句！没有标点" {
				t.Fatal(msgs, err)
			}
		})
	}
}

func oneDelta(_ context.Context, delta func(string) error) error { return delta("甲。乙。丙") }

func TestTextReplyRequiresVisibleContent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		chunks []string
		want   string
	}{
		{"no deltas", nil, ""},
		{"blank deltas", []string{" ", "\t\n", "　"}, ""},
		{"empty question", []string{"<follow", "up> </followup>"}, ""},
		{"leading space", []string{" ", "\t", "How", "?"}, " \tHow?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			llm := func(_ context.Context, emit func(string) error) error {
				for _, chunk := range tc.chunks {
					if err := emit(chunk); err != nil {
						return err
					}
				}
				return nil
			}
			url := speechServer(t, newTestStore(t), "pcm", "whole", llm, nil)
			conn, _ := dialControl(t, url)
			sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
			id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
			sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "answer", TextOnly: true}})
			accepted := expectEvent(t, conn, FrameChatAccepted).Data.(map[string]any)
			want := []SnapshotMessage{{Role: "user", Text: "answer"}}
			if tc.want == "" {
				failure := expectEvent(t, conn, FrameError).Data.(map[string]any)
				if failure["kind"] != "llm" || failure["session_id"] != id || failure["reply_id"] != accepted["reply_id"] ||
					!strings.Contains(failure["message"].(string), "未收到回复") {
					t.Fatalf("wrong generation failure: %+v", failure)
				}
			} else {
				var got string
				for len(got) < len(tc.want) {
					got += expectEvent(t, conn, FrameLLMDelta).Data.(map[string]any)["text"].(string)
				}
				if got != tc.want {
					t.Fatalf("reply = %q, want %q", got, tc.want)
				}
				expectEvent(t, conn, FrameLLMEnd)
				want = append(want, SnapshotMessage{Role: "assistant", Text: tc.want})
			}
			_, snap := dialControl(t, url)
			if snap.SessionID != id || !slices.Equal(snap.Messages, want) {
				t.Fatalf("unexpected persisted turns: %+v", snap.Messages)
			}
		})
	}
}

func TestReplyFallbackIsLimitedToFirstUnsentSegment(t *testing.T) {
	for _, tc := range []struct {
		name, mode, result string
		emit               bool
		calls              []string
	}{
		{"fallback", "sentence", "sent", false, []string{"甲。", "甲。乙。丙"}},
		{"both failed", "sentence", "failed", false, []string{"甲。", "甲。乙。丙"}},
		{"partial", "sentence", "unknown", true, []string{"甲。"}},
		{"whole", "whole", "failed", false, []string{"甲。乙。丙"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make(chan string, 5)
			tts := func(ctx context.Context, text string, chunk func([]byte) error) error {
				calls <- text
				if tc.name == "fallback" && text == "甲。乙。丙" {
					return chunk(pcmTone(1200, 24000))
				}
				if tc.emit {
					_ = chunk(pcmTone(1200, 24000))
				}
				return errors.New("controlled failure")
			}
			w := startReply(t, speechServer(t, newTestStore(t), "pcm", tc.mode, oneDelta, tts))
			state := w.until(t, FrameReplyEnd)
			if state.Result != tc.result || state.Fallback != (len(tc.calls) == 2) || len(calls) != len(tc.calls) || state.ResumeFrom != 0 {
				t.Fatal(state, len(calls))
			}
			for _, text := range tc.calls {
				if got := receive(t, calls); got != text {
					t.Fatal(got)
				}
			}
			if tc.emit && len(w.packets) != 1 {
				t.Fatal("expected partial transmission")
			}
			if (tc.result != "sent") != slices.Equal(w.failures, []string{"tts"}) {
				t.Fatal(w.failures)
			}
		})
	}
}

func TestReplyResumeOnlyUnsentSuffixAfterReconnect(t *testing.T) {
	for _, result := range []string{"ready", "unknown", "restart", "disconnect"} {
		t.Run(result, func(t *testing.T) {
			calls := make(chan string, 8)
			attempt := 0
			tts := func(ctx context.Context, text string, chunk func([]byte) error) error {
				calls <- text
				if text == "乙。" {
					attempt++
					if attempt <= 2 {
						return errors.New("second unavailable")
					}
				}
				return chunk(pcmTone(1200, 24000))
			}
			f := newControlFixture(t)
			defer f.closeStore()
			url := speechServer(t, f.store, "pcm", "sentence", oneDelta, tts)
			w := startReply(t, url)
			state := w.until(t, FrameReplyEnd)
			if state.Result != "waiting" || state.ResumeFrom != 0 || !slices.Equal(w.ends, []int{1}) || !slices.Equal(w.failures, []string{"tts"}) {
				t.Fatal(state)
			}
			other, _ := dialControl(t, url)
			sendEnvelope(t, other, Envelope{Type: FrameAudioPlayback, Data: ReplyState{ReplyRef: w.ReplyRef, SegmentIndex: 1, Result: "unknown"}})
			sendEnvelope(t, other, Envelope{Type: FrameSessionStart})
			expectEvent(t, other, FrameSessionStatus)
			_ = other.Close(websocket.StatusNormalClosure, "")
			w.ack(t, 2, "ready")
			if result == "unknown" {
				w.ack(t, 1, "unknown")
				state = w.until(t, FrameReplyStatus)
				if state.Result != "unknown" || state.ResumeFrom != 0 {
					t.Fatal(state)
				}
			} else if result != "disconnect" {
				w.ack(t, 1, "ready")
				state = w.until(t, FrameReplyStatus)
				if state.Result != "resumable" || state.ResumeFrom != 2 || state.Confirmed != 1 {
					t.Fatal(state)
				}
			}
			_ = w.Close(websocket.StatusNormalClosure, "")
			if result == "restart" {
				f.closeStore()
				f.openStore(t)
				url = speechServer(t, f.store, "pcm", "whole", oneDelta, tts)
			}
			conn, snap := dialControl(t, url)
			if !snap.Control || snap.Reply == nil || snap.PlaybackMode != "sentence" || len(snap.Messages) != 2 {
				t.Fatal(snap)
			}
			w.Conn = conn
			if result != "ready" {
				expected := "unknown"
				if result == "restart" {
					expected = "restart"
				}
				if snap.Reply.Result != expected || snap.Reply.ResumeFrom != 0 {
					t.Fatal(snap.Reply)
				}
				sendEnvelope(t, conn, Envelope{Type: FrameAudioResume, Data: ReplyState{ReplyRef: w.ReplyRef, ResumeFrom: 2, Attempt: 1}})
				sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
				expectEvent(t, conn, FrameSessionStatus)
				if len(calls) != 2 {
					t.Fatal("replayed")
				}
				return
			}
			if snap.Reply.ResumeFrom != 2 {
				t.Fatal(snap.Reply)
			}
			wrong := state
			wrong.ResumeFrom = 1
			sendEnvelope(t, conn, Envelope{Type: FrameAudioResume, Data: wrong})
			wrong = state
			wrong.ReplyID++
			sendEnvelope(t, conn, Envelope{Type: FrameAudioResume, Data: wrong})
			sendEnvelope(t, conn, Envelope{Type: FrameAudioResume, Data: state})
			if got := w.until(t, FrameReplyStatus); got.Result != "sending" || got.Attempt != 2 {
				t.Fatal(got)
			}
			retry := w.until(t, FrameReplyEnd)
			if retry.Result != "resumable" || retry.ResumeFrom != 2 || retry.Attempt != 2 {
				t.Fatal(retry)
			}
			// Replay the prior click after the retry failed at the same index.
			sendEnvelope(t, conn, Envelope{Type: FrameAudioResume, Data: state})
			sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
			expectEvent(t, conn, FrameSessionStatus)
			sendEnvelope(t, conn, Envelope{Type: FrameAudioResume, Data: retry})
			if got := w.until(t, FrameReplyEnd); got.Result != "sent" || !slices.Equal(w.ends, []int{1, 2, 3}) {
				t.Fatal(got, w.ends)
			}
			w.ack(t, 2, "ready")
			w.ack(t, 3, "ready")
			if got := w.until(t, FrameReplyStatus); got.Result != "ready" {
				t.Fatal(got)
			}
			if len(calls) != 5 {
				t.Fatal(len(calls))
			}
			for _, want := range []string{"甲。", "乙。", "乙。", "乙。", "丙"} {
				if got := receive(t, calls); got != want {
					t.Fatal(got)
				}
			}
			msgs, err := f.store.Messages(w.SessionID)
			if err != nil || len(msgs) != 2 || msgs[1].Content != "甲。乙。丙" {
				t.Fatal(msgs, err)
			}
		})
	}
}

func TestReplyFailedGenerationStopsAudioAndPreservesFragment(t *testing.T) {
	release := make(chan struct{})
	llm := func(ctx context.Context, delta func(string) error) error {
		if err := delta("甲。乙。"); err != nil {
			return err
		}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return errors.New("incomplete")
	}
	canceled := make(chan bool, 1)
	started := make(chan bool, 1)
	tts := func(ctx context.Context, text string, chunk func([]byte) error) error {
		if text == "甲。" {
			return chunk(pcmTone(1200, 24000))
		}
		started <- true
		<-ctx.Done()
		canceled <- true
		return ctx.Err()
	}
	store := newTestStore(t)
	url := speechServer(t, store, "pcm", "sentence", llm, tts)
	w := startReply(t, url)
	w.until(t, FrameSegmentEnd)
	w.ack(t, 1, "ready")
	receive(t, started)
	close(release)
	state := w.until(t, FrameReplyEnd)
	w.until(t, FrameError)
	receive(t, canceled)
	if state.Result != "incomplete" || state.Partial != "甲。乙。" || state.Fallback || w.done != 0 || !slices.Equal(w.failures, []string{"llm"}) {
		t.Fatal(state, w)
	}
	_ = w.Close(websocket.StatusNormalClosure, "")
	_, snap := dialControl(t, url)
	if len(snap.Messages) != 1 || snap.Reply == nil || snap.Reply.Partial != state.Partial {
		t.Fatal(snap)
	}
}

func TestReplyInterruptionDropsLateChunksAndQueuedText(t *testing.T) {
	for _, stage := range []string{"generating", "synthesizing", "queued", "playing"} {
		t.Run(stage, func(t *testing.T) {
			canceled := make(chan bool, 2)
			waiting := make(chan bool, 1)
			calls := make(chan string, 4)
			number := 0
			llm := func(ctx context.Context, delta func(string) error) error {
				number++
				if number > 1 {
					return delta("新的。")
				}
				if stage == "generating" {
					waiting <- true
					<-ctx.Done()
					canceled <- true
					return delta("迟到。")
				}
				return delta("甲。乙。丙")
			}
			tts := func(ctx context.Context, text string, chunk func([]byte) error) error {
				calls <- text
				if text == "新的。" || (stage == "queued" && text == "甲。") {
					return chunk(pcmTone(1200, 24000))
				}
				if stage == "playing" {
					if err := chunk(pcmTone(1200, 24000)); err != nil {
						return err
					}
				}
				waiting <- true
				<-ctx.Done()
				canceled <- chunk(pcmTone(1200, 24000)) != nil
				return ctx.Err()
			}
			store := newTestStore(t)
			w := startReply(t, speechServer(t, store, "pcm", "sentence", llm, tts))
			receive(t, waiting)
			if stage != "generating" {
				if stage == "queued" {
					w.until(t, FrameSegmentEnd)
				}
				if w.done == 0 {
					w.until(t, FrameLLMEnd)
				}
			}
			writeVoiceFrames(t, w.Conn, "pcm", 4, 6)
			for {
				env := readEnvelope(t, w.Conn)
				if env.Type == FrameBargeIn {
					break
				}
				if env.Type != FrameSegmentEnd {
					t.Fatal(env)
				}
			}
			if !receive(t, canceled) {
				t.Fatal("accepted late audio")
			}
			next := expectEvent(t, w.Conn, FrameAsrResult).Data.(map[string]any)
			if next["text"] != "new input" || next["reply_id"] == float64(w.ReplyID) {
				t.Fatal(next)
			}
			w.ReplyID = uint32(next["reply_id"].(float64))
			w.until(t, FrameReplyEnd)
			sendEnvelope(t, w.Conn, Envelope{Type: FrameSessionEnd})
			expectEvent(t, w.Conn, FrameSessionIdle)
			msgs, err := store.Messages(w.SessionID)
			if err != nil || len(msgs) < 3 || msgs[len(msgs)-2].Content != "new input" || msgs[len(msgs)-1].Content != "新的。" {
				t.Fatal(err, msgs)
			}
			for len(calls) > 0 {
				if got := receive(t, calls); got == "丙" || got == "迟到。" {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestReplyQuestionMarkersNeverReachAudioOrHistory(t *testing.T) {
	for _, wire := range []string{"opus", "pcm"} {
		t.Run(wire, func(t *testing.T) {
			tail := make(chan struct{})
			llm := func(ctx context.Context, delta func(string) error) error {
				for _, part := range []string{"<", "q"} {
					if err := delta(part); err != nil {
						return err
					}
				}
				if err := delta(">首问？</q"); err != nil {
					return err
				}
				select {
				case <-tail:
				case <-ctx.Done():
					return ctx.Err()
				}
				for _, part := range []string{"><fo", "llowup>追问？</follow", "up>"} {
					if err := delta(part); err != nil {
						return err
					}
				}
				return nil
			}
			calls := make(chan string, 4)
			tts := func(ctx context.Context, text string, chunk func([]byte) error) error {
				calls <- text
				return chunk(pcmTone(2400, 24000))
			}
			store := newTestStore(t)
			w := startReply(t, speechServer(t, store, wire, "sentence", llm, tts))
			w.until(t, FrameSegmentEnd)
			if w.done != 0 || receive(t, calls) != "首问？" {
				t.Fatal("marker reached speech or delayed first segment")
			}
			close(tail)
			w.until(t, FrameReplyEnd)
			if receive(t, calls) != "追问？" {
				t.Fatal("marker reached follow-up")
			}
			msgs, err := store.Messages(w.SessionID)
			if err != nil || len(msgs) != 2 || msgs[1].Content != "首问？追问？" {
				t.Fatal("unexpected transcript", err)
			}
		})
	}
}

package transport

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func duplexReply(t *testing.T, wire, mode, text string, samples int) (*wireReply, <-chan string) {
	t.Helper()
	calls := make(chan string, 40)
	url := speechServer(t, newTestStore(t), wire, mode,
		func(_ context.Context, emit func(string) error) error { return emit(text) },
		func(ctx context.Context, s string, chunk func([]byte) error) error {
			calls <- s
			return chunk(pcmTone(samples, 24000))
		})
	return startReply(t, url+"&duplex=1"), calls
}

func TestDuplexIsolatedPulseKeepsPlaying(t *testing.T) {
	for _, wire := range []string{"opus", "pcm"} {
		t.Run(wire, func(t *testing.T) {
			r, _ := duplexReply(t, wire, "whole", "first", 4800)
			r.until(t, FrameReplyEnd)
			writeVoiceFrames(t, r.Conn, wire, 1, 6)
			if sessionIDOf(t, expectEvent(t, r.Conn, "audio.duck")) != r.SessionID {
				t.Fatal("wrong session")
			}
			// Acknowledgement still belongs to the playing reply, with no ASR or new input.
			r.ack(t, 1, "ready")
			if got := r.until(t, FrameReplyStatus); got.Result != "ready" {
				t.Fatal(got)
			}
		})
	}
}

func TestDuplexConfirmOrSupersede(t *testing.T) {
	for _, action := range []string{"voice", "text", "end", "mic"} {
		t.Run(action, func(t *testing.T) {
			r, _ := duplexReply(t, "pcm", "whole", "first", 4800)
			r.until(t, FrameReplyEnd)
			writeVoiceFrames(t, r.Conn, "pcm", 2, 0)
			expectEvent(t, r.Conn, "audio.duck")
			switch action {
			case "mic":
				sendEnvelope(t, r.Conn, Envelope{Type: FrameCaptureStop, Data: SessionRef{SessionID: r.SessionID}})
				writeVoiceFrames(t, r.Conn, "pcm", 1, 4)
				expectEvent(t, r.Conn, FrameDuck)
				r.ack(t, 1, "ready")
				if got := r.until(t, FrameReplyStatus); got.Result != "ready" {
					t.Fatal(got)
				}
			case "text":
				sendEnvelope(t, r.Conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "text"}})
				r.ReplyID = uint32(expectEvent(t, r.Conn, FrameChatAccepted).Data.(map[string]any)["reply_id"].(float64))
				r.until(t, FrameReplyEnd)
			case "end":
				sendEnvelope(t, r.Conn, Envelope{Type: FrameSessionEnd})
				expectEvent(t, r.Conn, FrameSessionIdle)
			case "voice":
				writeVoiceFrames(t, r.Conn, "pcm", 2, 5)
				expectEvent(t, r.Conn, FrameBargeIn)
				r.ReplyID = uint32(expectEvent(t, r.Conn, FrameAsrResult).Data.(map[string]any)["reply_id"].(float64))
				r.until(t, FrameReplyEnd)
			}
		})
	}
}

func TestDuplexBatchAndWindow(t *testing.T) {
	for _, wire := range []string{"opus", "pcm"} {
		t.Run(wire, func(t *testing.T) {
			long := strings.Repeat("长", 61) + "。"
			r, calls := duplexReply(t, wire, "sentence", "首句。甲。乙。丙。丁。戊。"+long+"尾。", 2400)
			want := []string{"首句。", "甲。乙。丙。丁。", "戊。", long, "尾。"}
			for i, part := range want {
				if got := receive(t, calls); got != part {
					t.Fatalf("batch %d: %q", i+1, got)
				}
				r.until(t, FrameSegmentEnd)
				if i == 0 {
					continue
				}
				r.ack(t, i+1, "ready") // cannot skip the first unconfirmed boundary
				select {
				case extra := <-calls:
					t.Fatalf("unbounded prefetch %q", extra)
				case <-time.After(25 * time.Millisecond):
				}
				r.ack(t, i, "ready")
			}
			r.until(t, FrameReplyEnd)
			r.ack(t, len(want), "ready")
			if got := r.until(t, FrameReplyStatus); got.Result != "ready" || got.Confirmed != len(want) {
				t.Fatal(got)
			}
		})
	}
}

func TestDuplexProgressIsNotPlayback(t *testing.T) {
	for _, wire := range []string{"opus", "pcm"} {
		t.Run(wire, func(t *testing.T) {
			r, _ := duplexReply(t, wire, "sentence", "一句。", 36000)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			read := func(barrier bool) int {
				for {
					kind, b, err := r.Read(ctx)
					if err != nil {
						t.Fatal(err)
					}
					if kind == websocket.MessageBinary {
						if len(b) <= 8 || binary.BigEndian.Uint32(b) != r.ReplyID || binary.BigEndian.Uint32(b[4:]) != 1 {
							t.Fatal("invalid packet")
						}
						r.packets = []int{1}
						if wire == "opus" {
							return 960
						}
						return (len(b) - 8) / 2
					}
					var env struct {
						Type FrameType
						Data ReplyRef
					}
					if json.Unmarshal(b, &env) != nil || env.Data.SessionID != r.SessionID {
						t.Fatalf("unexpected event %s", b)
					}
					// Generation commits independently of the first sentence. Its
					// completion may land between the last packet and the barrier.
					if barrier && env.Type == FrameSessionStatus {
						return 0
					}
					if env.Data.ReplyID != r.ReplyID || (env.Type != FrameLLMDelta && env.Type != FrameLLMEnd) {
						t.Fatalf("unexpected event %s", b)
					}
					if env.Type == FrameLLMEnd {
						r.done++
					}
				}
			}
			n := 0
			for n < 48000 {
				n += read(false)
			}
			if n != 48000 {
				t.Fatalf("sent %d samples before progress", n)
			}
			progress := func(attempt, played int) {
				sendEnvelope(t, r.Conn, Envelope{Type: "audio.progress", Data: map[string]any{"session_id": r.SessionID, "reply_id": r.ReplyID, "attempt": attempt, "played_samples": played}})
			}
			progress(2, 48000)
			progress(1, 72000)
			sendEnvelope(t, r.Conn, Envelope{Type: FrameSessionStart})
			if read(true) != 0 {
				t.Fatal("invalid progress released a packet")
			}
			progress(1, 24000)
			for n < 72000 {
				n += read(false)
			}
			got := r.until(t, FrameReplyEnd)
			if got.Result != "sent" || got.Confirmed != 0 || n != 72000 || r.done != 1 {
				t.Fatalf("progress confirmed playback: %+v %d", got, n)
			}
			r.ack(t, 1, "unknown")
			if got := r.until(t, FrameReplyStatus); got.Result != "unknown" || got.ResumeFrom != 0 {
				t.Fatal(got)
			}
		})
	}
}

// Even an unaligned pulse can span two 20 ms packets. Confirm that the
// decoder tail doesn't turn it into an interruption at any frame phase.
func TestDuplexPulsePhases(t *testing.T) {
	for _, wire := range []string{"opus", "pcm"} {
		t.Run(wire, func(t *testing.T) {
			r, _ := duplexReply(t, wire, "whole", "keep playing", 4800)
			r.until(t, FrameReplyEnd)
			var frames [][]int16
			for phase := 0; phase < 960; phase += 48 {
				wave := make([]int16, 960*6)
				copy(wave[phase:], testSpeechSamples())
				for i := 0; i < len(wave); i += 960 {
					frames = append(frames, wave[i:i+960])
				}
			}
			var packets [][]byte
			if wire == "opus" {
				packets = encodeOpusFrames(t, frames)
			} else {
				for _, frame := range frames {
					packets = append(packets, pcmBytes(frame))
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			for _, frame := range packets {
				if err := r.Write(ctx, websocket.MessageBinary, frame); err != nil {
					t.Fatal(err)
				}
			}
			r.ack(t, 1, "ready")
			for range 20 {
				expectEvent(t, r.Conn, FrameDuck)
			}
			if got := r.until(t, FrameReplyStatus); got.Result != "ready" {
				t.Fatal(got)
			}
		})
	}
}

func TestDuplexOpening(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		url, llm, _ := openingServer(t, fakeTTS{pcmTone(480, 24000)})
		c, _ := dialControl(t, url+"&reply_audio=1&duplex=1")
		sendEnvelope(t, c, startOpening("voice"))
		id := openingState(t, c, "pending", "idle")["session_id"]
		receive(t, llm).result <- "Question?"
		o := openingState(t, c, "ready", "pending")["opening"].(map[string]any)
		if kind, _, err := c.Read(t.Context()); err != nil || kind != websocket.MessageBinary {
			t.Fatal(kind, err)
		}
		expectEvent(t, c, FrameOpeningAudioEnd)
		writeVoiceFrames(t, c, "pcm", 1, 4)
		duck := expectEvent(t, c, FrameDuck).Data.(map[string]any)
		if duck["playback_id"] != o["playback_id"] || duck["session_id"] != id {
			t.Fatal(duck)
		}
		if interrupt {
			writeVoiceFrames(t, c, "pcm", 4, 4)
			expectEvent(t, c, FrameDuck)
			openingState(t, c, "ready", "skipped")
			expectEvent(t, c, FrameBargeIn)
			expectEvent(t, c, FrameAsrResult)
			c.CloseNow()
		} else {
			sendEnvelope(t, c, Envelope{Type: FrameOpeningPlayback, Data: map[string]any{"session_id": id, "playback_id": o["playback_id"], "result": "ready"}})
			openingState(t, c, "ready", "ready")
			// Once the sound has drained, an equally short answer is accepted.
			writeVoiceFrames(t, c, "pcm", 1, 4)
			expectEvent(t, c, FrameBargeIn)
			expectEvent(t, c, FrameAsrResult)
			c.CloseNow()
		}
	}
}

func TestDuplexWindowStall(t *testing.T) {
	r, calls := duplexReply(t, "pcm", "sentence", "首句。甲。乙。丙。丁。尾句。", 4800)
	r.until(t, FrameSegmentEnd)
	r.until(t, FrameSegmentEnd)
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	kind, raw, err := r.Read(ctx)
	var end struct {
		Type FrameType
		Data ReplyState
	}
	if err != nil || kind != websocket.MessageText || json.Unmarshal(raw, &end) != nil || end.Type != FrameReplyEnd || end.Data.Result != "unknown" || end.Data.Confirmed != 0 || end.Data.ResumeFrom != 0 || len(calls) != 2 {
		t.Fatalf("missing progress should stop playback: %+v %v", end, err)
	}
}

func TestDuplexWindowCancellation(t *testing.T) {
	for _, reason := range []string{"text", "disconnect", "voice", "end"} {
		t.Run(reason, func(t *testing.T) {
			r, calls := duplexReply(t, "pcm", "sentence", "首句。甲。乙。丙。丁。尾句。", 4800)
			r.until(t, FrameSegmentEnd)
			r.until(t, FrameSegmentEnd)
			if len(calls) != 2 {
				t.Fatal("unexpected extra synthesis")
			}
			switch reason {
			case "text":
				sendEnvelope(t, r.Conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "cancel", TextOnly: true}})
				expectEvent(t, r.Conn, FrameChatAccepted)
				expectEvent(t, r.Conn, FrameLLMDelta)
				expectEvent(t, r.Conn, FrameLLMEnd)
			case "disconnect":
				writeVoiceFrames(t, r.Conn, "pcm", 1, 0)
				expectEvent(t, r.Conn, FrameDuck)
				r.CloseNow()
			case "voice":
				writeVoiceFrames(t, r.Conn, "pcm", 4, 0)
				expectEvent(t, r.Conn, FrameDuck)
				expectEvent(t, r.Conn, FrameBargeIn)
			case "end":
				sendEnvelope(t, r.Conn, Envelope{Type: FrameSessionEnd})
				expectEvent(t, r.Conn, FrameSessionIdle)
			}
			if len(calls) != 2 {
				t.Fatal("dispatched after cancellation")
			}
		})
	}
}

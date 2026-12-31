package transport

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func openingState(t *testing.T, conn *websocket.Conn, text, audio string) map[string]any {
	t.Helper()
	env := expectEvent(t, conn, FrameSessionStatus)
	data := env.Data.(map[string]any)
	state, ok := data["opening"].(map[string]any)
	if !ok || state["text"] != text || state["audio"] != audio || data["status"] != "active" {
		t.Fatalf("want %s/%s, got %+v", text, audio, env)
	}
	return data
}

func TestOpeningTextIsCommittedOnce(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	if _, err := f.store.EnsurePracticeConfig(interview.Constraint{}); err != nil {
		t.Fatal(err)
	}
	url := f.server(t, nil)
	conn, _ := dialControl(t, url)
	start := Envelope{Type: FrameSessionStart, Data: map[string]string{"opening_mode": "text", "practice_config_id": "default"}}
	sendEnvelope(t, conn, start)
	id := openingState(t, conn, "pending", "skipped")["session_id"]
	ready := openingState(t, conn, "ready", "skipped")
	if ready["opening"].(map[string]any)["question"] != "interviewer reply" {
		t.Fatal(ready)
	}
	sendEnvelope(t, conn, start)
	if openingState(t, conn, "ready", "skipped")["session_id"] != id {
		t.Fatal("duplicate start")
	}
	conn.CloseNow()
	conn, snap := dialControl(t, url)
	if !snap.Control || snap.SessionID != id || len(snap.Messages) != 1 || snap.Messages[0].Role != "assistant" || snap.Messages[0].Text != "interviewer reply" {
		t.Fatalf("snapshot: %+v", snap)
	}
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	idle := expectEvent(t, conn, FrameSessionIdle).Data.(map[string]any)
	if idle["scoring"] != false || len(idle["messages"].([]any)) != 1 {
		t.Fatalf("idle: %+v", idle)
	}
}

type openingRequest struct {
	system   string
	messages []model.Message
	result   chan string
}

type openingModel chan openingRequest

func (m openingModel) StreamChat(ctx context.Context, system string, msgs []model.Message, delta func(string) error) error {
	r := openingRequest{system, msgs, make(chan string, 1)}
	select {
	case m <- r:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case resp := <-r.result:
		return delta(resp)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func openingServer(t *testing.T, tts model.TTS) (string, openingModel, *storage.Store) {
	t.Helper()
	return openingWithStore(t, tts, newTestStore(t))
}

func openingWithStore(t *testing.T, tts model.TTS, store *storage.Store) (string, openingModel, *storage.Store) {
	t.Helper()
	if _, err := store.EnsurePracticeConfig(interview.Constraint{Persona: "Interviewer A", QuestionBank: []string{"  ", "A topic", "another"}}); err != nil {
		t.Fatal(err)
	}
	llm := make(openingModel, 10)
	provider := &model.Providers{LLM: llm, TTS: tts, ASR: fakeASR{"speech"}}
	srv := httptest.NewServer(http.HandlerFunc(NewServer(provider, NewConversation(session.NewSession(0), store), interview.Constraint{}, analysis.NewScorer(&countingScoringLLM{}, nil), testVADConfig(), 24000).Handle))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?audio=pcm", llm, store
}

func retryOpening(id any, stage string, attempt int) Envelope {
	return Envelope{Type: FrameSessionStart, Data: map[string]any{"session_id": id, "retry_opening": stage, "opening_attempt": attempt}}
}

func startOpening(mode string) Envelope {
	return Envelope{Type: FrameSessionStart, Data: map[string]any{"opening_mode": mode, "practice_config_id": "default"}}
}

func TestOpeningEmptyRetryAndNextPractice(t *testing.T) {
	url, llm, store := openingServer(t, fakeTTS{})
	conn, _ := dialControl(t, url)
	sendEnvelope(t, conn, startOpening("text"))
	id := openingState(t, conn, "pending", "skipped")["session_id"]
	req := receive(t, llm)
	if len(req.messages) != 0 || !strings.Contains(req.system, "Interviewer A") || !strings.HasSuffix(req.system, "A topic") {
		t.Fatal(req)
	}
	sendEnvelope(t, conn, startOpening("text"))
	openingState(t, conn, "pending", "skipped")
	observer, _ := dialControl(t, url)
	req.result <- " \t"
	failed := openingState(t, conn, "failed", "skipped")
	if failed["opening"].(map[string]any)["message"] == nil {
		t.Fatal("missing error")
	}
	openingState(t, observer, "failed", "skipped")
	// Only the connection that invoked this provider should invalidate its check.
	failure := expectEvent(t, conn, FrameError).Data.(map[string]any)
	if failure["kind"] != "llm" || failure["session_id"] != id {
		t.Fatalf("wrong opening failure: %+v", failure)
	}
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "not an answer", TextOnly: true}})
	expectEvent(t, conn, FrameError)
	if _, err := store.UpdatePracticeConfig("default", storage.PracticeConfig{Name: "B", Persona: "Interviewer B"}); err != nil {
		t.Fatal(err)
	}
	sendEnvelope(t, conn, startOpening("text"))
	openingState(t, conn, "failed", "skipped")
	openingState(t, observer, "failed", "skipped")
	retry := retryOpening(id, "text", 1)
	sendEnvelope(t, conn, retry)
	openingState(t, conn, "pending", "skipped")
	r := receive(t, llm)
	if r.system != req.system || len(r.messages) != 0 {
		t.Fatal(r)
	}
	r.result <- "Question A?"
	if openingState(t, conn, "ready", "skipped")["session_id"] != id {
		t.Fatal("new session on retry")
	}
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	ended := expectEvent(t, conn, FrameSessionIdle).Data.(map[string]any)
	if ended["score_status"] != "skipped" || len(ended["messages"].([]any)) != 1 {
		t.Fatal(ended)
	}
	sendEnvelope(t, conn, retry)
	expectEvent(t, conn, FrameError)
	sendEnvelope(t, conn, startOpening("text"))
	if openingState(t, conn, "pending", "skipped")["session_id"] == id {
		t.Fatal("reused session")
	}
	b := receive(t, llm)
	if len(b.messages) != 0 || !strings.Contains(b.system, "Interviewer B") || strings.Contains(b.system, "A topic") || !strings.Contains(b.system, "rubric") {
		t.Fatal(b)
	}
	b.result <- "Question B?"
	openingState(t, conn, "ready", "skipped")
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "answer", TextOnly: true}})
	expectEvent(t, conn, FrameChatAccepted)
	reply := receive(t, llm)
	if len(reply.messages) != 2 || reply.messages[0].Content != "Question B?" || reply.messages[1].Content != "answer" || strings.Contains(reply.system, "Open this interview") {
		t.Fatal(reply)
	}
	reply.result <- "Follow-up"
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
}

func TestOpeningInterruptedBeforeQuestion(t *testing.T) {
	for _, action := range []string{"text", "speech", "end", "disconnect"} {
		t.Run(action, func(t *testing.T) {
			url, llm, _ := openingServer(t, fakeTTS{})
			conn, _ := dialControl(t, url)
			sendEnvelope(t, conn, startOpening("text"))
			id := openingState(t, conn, "pending", "skipped")["session_id"]
			req := receive(t, llm)
			switch action {
			case "disconnect":
				conn.CloseNow()
				next, snap := dialControl(t, url)
				if !snap.Control || snap.SessionID != id || snap.Opening == nil || snap.Opening.Text != "failed" || len(snap.Messages) != 0 {
					t.Fatalf("disconnect: %+v", snap)
				}
				sendEnvelope(t, next, retryOpening(id, "text", 1))
				openingState(t, next, "pending", "skipped")
				r := receive(t, llm)
				r.result <- "After reconnect"
				openingState(t, next, "ready", "skipped")
				return
			case "end":
				sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
				idle := expectEvent(t, conn, FrameSessionIdle).Data.(map[string]any)
				if idle["opening"].(map[string]any)["text"] != "skipped" || idle["score_status"] != "skipped" || len(idle["messages"].([]any)) != 0 {
					t.Fatal(idle)
				}
				return
			case "speech":
				writeVoiceFrames(t, conn, "pcm", 4, 5)
			case "text":
				sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "answer", TextOnly: true}})
			}
			openingState(t, conn, "skipped", "skipped")
			if action == "speech" {
				expectEvent(t, conn, FrameBargeIn)
				expectEvent(t, conn, FrameAsrResult)
			} else {
				expectEvent(t, conn, FrameChatAccepted)
			}
			req.result <- "ignored"
			reply := receive(t, llm)
			if len(reply.messages) != 1 || reply.messages[0].Role != "user" {
				t.Fatal(reply)
			}
			reply.result <- "follow-up"
			expectEvent(t, conn, FrameLLMDelta)
			expectEvent(t, conn, FrameLLMEnd)
			sendEnvelope(t, conn, startOpening("text"))
			openingState(t, conn, "skipped", "skipped")
			conn.CloseNow()
			_, snap := dialControl(t, url)
			if snap.Opening.Text != "skipped" || len(snap.Messages) != 2 || snap.Messages[1].Text != "follow-up" {
				t.Fatal(snap)
			}
		})
	}
}

func TestOpeningAudioRequiresPlaybackReceipt(t *testing.T) {
	url, llm, _ := openingServer(t, fakeTTS{pcmTone(480, 24000)})
	conn, _ := dialControl(t, url)
	other, _ := dialControl(t, url)
	sendEnvelope(t, conn, startOpening("voice"))
	id := openingState(t, conn, "pending", "idle")["session_id"]
	if openingState(t, other, "pending", "idle")["control"] != false {
		t.Fatal("second controller")
	}
	receive(t, llm).result <- "Question?"
	playback := func() any {
		t.Helper()
		data := openingState(t, conn, "ready", "pending")["opening"].(map[string]any)
		openingState(t, other, "ready", "pending")
		if data["question"] != "Question?" || data["playback_id"] == nil {
			t.Fatal(data)
		}
		typ, b, err := conn.Read(t.Context())
		if err != nil || typ != websocket.MessageBinary || len(b) == 0 {
			t.Fatalf("audio %v %v", typ, err)
		}
		done := expectEvent(t, conn, "opening.audio.end")
		if done.Data.(map[string]any)["playback_id"] != data["playback_id"] || sessionIDOf(t, done) != id {
			t.Fatal(done)
		}
		return data["playback_id"]
	}
	report := func(c *websocket.Conn, pid any, outcome string) {
		sendEnvelope(t, c, Envelope{Type: "opening.playback", Data: map[string]any{"session_id": id, "playback_id": pid, "result": outcome}})
	}
	first := playback()
	report(other, first, "ready")
	sendEnvelope(t, conn, startOpening("voice"))
	openingState(t, conn, "ready", "pending")
	openingState(t, other, "ready", "pending")
	report(conn, first, "failed")
	openingState(t, conn, "ready", "failed")
	openingState(t, other, "ready", "failed")
	sendEnvelope(t, conn, retryOpening(id, "audio", 1))
	second := playback()
	if first == second {
		t.Fatal("reused playback id")
	}
	report(conn, first, "failed")
	report(conn, second, "ready")
	openingState(t, conn, "ready", "ready")
	openingState(t, other, "ready", "ready")
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	ended := expectEvent(t, conn, FrameSessionIdle).Data.(map[string]any)
	if len(ended["messages"].([]any)) != 1 || ended["score_status"] != "skipped" || len(llm) != 0 {
		t.Fatal(ended)
	}
}

func TestOpeningSaveFailureAllowsRetry(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	url, llm, _ := openingWithStore(t, fakeTTS{}, f.store)
	conn, _ := dialControl(t, url)
	sendEnvelope(t, conn, startOpening("text"))
	id := openingState(t, conn, "pending", "skipped")["session_id"]
	r := receive(t, llm)
	lock, err := sql.Open("sqlite", f.dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err = lock.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	r.result <- "uncommitted"
	failed := openingState(t, conn, "failed", "skipped")["opening"].(map[string]any)
	if failed["question"] != nil || !strings.Contains(failed["message"].(string), "保存") {
		t.Fatal(failed)
	}
	if _, err = lock.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	sendEnvelope(t, conn, retryOpening(id, "text", 1))
	openingState(t, conn, "pending", "skipped")
	receive(t, llm).result <- "committed"
	openingState(t, conn, "ready", "skipped")
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	msgs := expectEvent(t, conn, FrameSessionIdle).Data.(map[string]any)["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["text"] != "committed" {
		t.Fatal(msgs)
	}
}

func TestOpeningAnswerInvalidatesPlaybackRetry(t *testing.T) {
	url, llm, _ := openingServer(t, fakeTTS{})
	conn, _ := dialControl(t, url)
	sendEnvelope(t, conn, startOpening("voice"))
	id := openingState(t, conn, "pending", "idle")["session_id"]
	receive(t, llm).result <- "Question?"
	openingState(t, conn, "ready", "pending")
	openingState(t, conn, "ready", "failed")
	failure := expectEvent(t, conn, FrameError).Data.(map[string]any)
	if failure["kind"] != "tts" || failure["session_id"] != id {
		t.Fatalf("missing audio must invalidate speech synthesis: %+v", failure)
	}
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "answer", TextOnly: true}})
	openingState(t, conn, "ready", "failed")
	expectEvent(t, conn, FrameChatAccepted)
	sendEnvelope(t, conn, retryOpening(id, "audio", 1))
	if openingState(t, conn, "ready", "failed")["opening"].(map[string]any)["retry_closed"] != true {
		t.Fatal("replay still offered after an answer")
	}
	receive(t, llm).result <- "follow-up"
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
}

func TestOpeningSynthesisFailureOnlyInvalidatesCaller(t *testing.T) {
	tts := audioScript(func(context.Context, string, func([]byte) error) error {
		return context.DeadlineExceeded
	})
	url, llm, _ := openingServer(t, tts)
	conn, _ := dialControl(t, url)
	observer, _ := dialControl(t, url)
	sendEnvelope(t, conn, startOpening("voice"))
	id := openingState(t, conn, "pending", "idle")["session_id"]
	openingState(t, observer, "pending", "idle")
	receive(t, llm).result <- "Question?"
	for _, page := range []*websocket.Conn{conn, observer} {
		openingState(t, page, "ready", "pending")
		openingState(t, page, "ready", "failed")
	}
	failure := expectEvent(t, conn, FrameError).Data.(map[string]any)
	if failure["kind"] != "tts" || failure["session_id"] != id || failure["message"] != model.FailureMessage(context.DeadlineExceeded) {
		t.Fatalf("wrong synthesis error: %+v", failure)
	}
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	for _, page := range []*websocket.Conn{conn, observer} {
		ended := expectEvent(t, page, FrameSessionIdle).Data.(map[string]any)
		if messages := ended["messages"].([]any); len(messages) != 1 || messages[0].(map[string]any)["text"] != "Question?" {
			t.Fatalf("lost question: %+v", ended)
		}
	}
}

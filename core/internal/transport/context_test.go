package transport

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func TestContextOpeningBudgetBeforeStart(t *testing.T) {
	for _, mode := range []string{"voice", "text"} {
		t.Run(mode, func(t *testing.T) {
			store := newTestStore(t)
			// The base prompt fits. Repeating the topic for the first question does not.
			p, err := store.EnsurePracticeConfig(interview.Constraint{QuestionBank: []string{strings.Repeat("题", 4100)}})
			if err != nil {
				t.Fatal(err)
			}
			if utf8.RuneCountInString(p.Constraint().SystemPrompt()) >= 8192 || utf8.RuneCountInString(openingPrompt(p)) <= 8192 {
				t.Fatal("invalid test prompt")
			}
			url, llm, _ := openingWithStore(t, fakeTTS{}, store)
			conn, _ := dialControl(t, url)
			sendEnvelope(t, conn, startOpening(mode))
			event := readEnvelope(t, conn)
			data := event.Data.(map[string]any)
			if event.Type != FrameError || data["kind"] != "context_budget" || data["session_id"] != nil {
				t.Fatalf("overlong opening gave %s, kind %v", event.Type, data["kind"])
			}
			other, snap := dialControl(t, url)
			other.CloseNow()
			if snap.Status != StatusIdle || snap.SessionID != "" || len(llm) != 0 {
				t.Fatal("rejected opening created a session or contacted the model")
			}
			if _, err := store.UpdatePracticeConfig(p.ID, storage.PracticeConfig{Name: "edited", Persona: "short"}); err != nil {
				t.Fatal(err)
			}
			sendEnvelope(t, conn, startOpening("text"))
			openingState(t, conn, "pending", "skipped")
			receive(t, llm).result <- "Question?"
			openingState(t, conn, "ready", "skipped")
		})
	}
}

func TestContextBudgetPreservesAcceptedAnswer(t *testing.T) {
	for _, size := range []int{8191, 8192, 8193} {
		store := newTestStore(t)
		c := interview.Constraint{Persona: "x", Rubric: []interview.RubricDimension{{Name: "depth"}}}
		c.Persona += strings.Repeat("甲", size-utf8.RuneCountInString(c.PlainPrompt()))
		if _, err := store.EnsurePracticeConfig(c); err != nil {
			t.Fatal(err)
		}
		url, llm, _ := openingWithStore(t, fakeTTS{}, store)
		conn, _ := dialControl(t, url)
		// Legacy start without an opening, as for a session saved before the limit.
		sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
		id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
		answer := "原始回答不可丢"
		sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: answer, TextOnly: true}})
		expectEvent(t, conn, FrameChatAccepted)
		errData := expectEvent(t, conn, FrameError).Data.(map[string]any)
		if errData["kind"] != "context_budget" || errData["session_id"] != id || !strings.Contains(errData["message"].(string), "已保存") || len(llm) != 0 {
			t.Fatalf("size %d: budget rejection lost its scope or called provider", size)
		}
		messages, err := store.Messages(id)
		if err != nil || len(messages) != 1 || messages[0].Content != answer {
			t.Fatalf("size %d: accepted answer not preserved", size)
		}
		sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
		expectEvent(t, conn, FrameSessionIdle)
		expectEvent(t, conn, FrameScoreResult)
	}
}

func TestContextLongChineseAnswer(t *testing.T) {
	url, llm, store := openingServer(t, fakeTTS{})
	conn, _ := dialControl(t, url)
	conn.SetReadLimit(1 << 20)
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
	answer := strings.Repeat("你🙂好。", 3200) + "必须仅用冷备节点甲。"
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: answer, TextOnly: true}})
	if expectEvent(t, conn, FrameChatAccepted).Data.(map[string]any)["text"] != answer {
		t.Fatal("accepted answer changed")
	}
	req := receive(t, llm)
	if len(req.messages) != 1 || !strings.HasSuffix(req.messages[0].Content, "…") || utf8.RuneCountInString(req.system+req.messages[0].Content) != 8192 || !utf8.ValidString(req.messages[0].Content) {
		t.Fatal("long answer not clipped to exact rune budget")
	}
	req.result <- "follow-up"
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "再问一次", TextOnly: true}})
	expectEvent(t, conn, FrameChatAccepted)
	req = receive(t, llm)
	if !strings.Contains(req.system, "必须仅用冷备节点甲。") || !strings.Contains(req.system, "Earlier key points:") || len(req.messages) != 2 || req.messages[1].Content != "再问一次" {
		t.Fatal("late constraint lost on next follow-up")
	}
	req.result <- "done"
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
	history, err := store.Messages(id)
	if err != nil || len(history) != 4 || history[0].Content != answer {
		t.Fatal("full original missing from SQLite")
	}
}

func TestContextOldOpeningRetryUsesSavedPrompt(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	original, err := f.store.EnsurePracticeConfig(interview.Constraint{Persona: strings.Repeat("原", 8200)})
	if err != nil {
		t.Fatal(err)
	}
	id, err := f.store.StartSessionWithOpening(original, false)
	if err != nil {
		t.Fatal(err)
	}
	f.closeStore()
	f.openStore(t)
	// Editing the current practice cannot fix the old session's snapshot.
	if _, err := f.store.UpdatePracticeConfig(original.ID, storage.PracticeConfig{Name: "new"}); err != nil {
		t.Fatal(err)
	}
	url, llm, _ := openingWithStore(t, fakeTTS{}, f.store)
	conn, snap := dialControl(t, url)
	if !snap.Control || snap.Opening == nil || snap.Opening.Text != "failed" {
		t.Fatal("expected interrupted opening")
	}
	sendEnvelope(t, conn, retryOpening(id, "text", snap.Opening.Attempt))
	data := expectEvent(t, conn, FrameError).Data.(map[string]any)
	if data["kind"] != "context_budget" || data["session_id"] != id || len(llm) != 0 {
		t.Fatal("retry bypassed the saved practice limit")
	}
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	expectEvent(t, conn, FrameSessionIdle)
	sendEnvelope(t, conn, startOpening("text"))
	openingState(t, conn, "pending", "skipped")
	receive(t, llm).result <- "New opening"
	openingState(t, conn, "ready", "skipped")
}

func TestContextMarkersFallBackAtOriginalLimit(t *testing.T) {
	p := storage.PracticeConfig{Persona: "x"}
	// Add only enough persona text to leave the original opening at its exact limit.
	n := 8192 - utf8.RuneCountInString(openingPrompt(p)) + utf8.RuneCountInString(interview.MarkerInstruction)
	p.Persona += strings.Repeat("甲", n)
	if !openingFits(p) || strings.Contains(openingPrompt(p), "<q>") || utf8.RuneCountInString(openingPrompt(p)) != 8192 {
		t.Fatal("marker instruction displaced opening")
	}
	p.Persona += "字"
	if openingFits(p) {
		t.Fatal("accepted oversized unmarked prompt")
	}
}

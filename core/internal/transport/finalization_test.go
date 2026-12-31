package transport

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/model"
)

func TestTransportFinalizationSurvivesRestart(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	asr := newHeldASR()
	f.asr = asr
	score := captureLLM{make(chan []model.Message, 4), `{"overall":82,"dimensions":[]}`}
	scorer := analysis.NewScorer(score, nil)
	conn, _ := dialControl(t, f.server(t, scorer))
	startTestSession(t, conn)
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "saved"}})
	expectEvent(t, conn, FrameChatAccepted)
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
	sendVoice(t, conn, "pcm", 6, 5)
	release := receive(t, asr.requests)
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "queued"}})
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
	conn.CloseNow()
	f.closeStore()
	f.openStore(t)
	restarted := f.server(t, scorer)
	next, snapshot := dialControl(t, restarted)
	want := []SnapshotMessage{{"user", "saved"}, {"assistant", "interviewer reply"}, {"user", "queued"}}
	if snapshot.Finalization == nil || len(snapshot.Finalization.Missing) != 1 || snapshot.Finalization.Missing[0].Reason != "restart" || snapshot.Finalization.Missing[0].Position != 1 {
		t.Fatalf("wrong recovery report: %+v", snapshot)
	}
	if snapshot.Status != StatusIdle || snapshot.SessionID != id || snapshot.Control || !slices.Equal(snapshot.Messages, want) {
		t.Fatalf("restart reopened finalizing session or lost queued text: %+v", snapshot)
	}
	got := receive(t, score.histories)
	if len(got) != 3 || got[2].Content != "queued" {
		t.Fatalf("recovered scoring input: %+v", got)
	}
	release <- "too late"
	receive(t, asr.returned)
	next.CloseNow()
	_, again := dialControl(t, restarted)
	if !slices.Equal(again.Messages, want) || len(score.histories) != 0 {
		t.Fatalf("recovery repeated: %+v", again)
	}
}

// Take SQLite's writer lock from another connection. The test neither knows
// the storage schema nor reads it; all assertions use public channel events.
func TestTransportFinalizationSaveRetry(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	asr := newHeldASR()
	f.asr = asr
	score := captureLLM{make(chan []model.Message, 4), `{"overall":82,"dimensions":[]}`}
	url := f.server(t, analysis.NewScorer(score, nil))
	conn, _ := dialControl(t, url)
	startTestSession(t, conn)
	sendVoice(t, conn, "pcm", 6, 0)
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
	release := receive(t, asr.requests)
	db, err := sql.Open("sqlite", f.dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	release <- "save once"
	ev := expectEvent(t, conn, FrameSessionStatus)
	info := ev.Data.(map[string]any)["finalization"].(map[string]any)
	if info["save_failed"] != true || info["pending"] != float64(0) {
		t.Fatalf("save failure: %+v", ev)
	}
	conn.CloseNow()
	next, snap := dialControl(t, url)
	if snap.Status != "finalizing" || snap.SessionID != id || snap.Control {
		t.Fatalf("snapshot after failed save: %+v", snap)
	}
	sendEnvelope(t, next, Envelope{Type: FrameSessionStart})
	if status := expectEvent(t, next, FrameSessionStatus); sessionIDOf(t, status) != id || len(score.histories) != 0 {
		t.Fatalf("premature completion: %+v", status)
	}
	if _, err := db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	sendEnvelope(t, next, Envelope{Type: FrameSessionEnd, Data: SessionRef{SessionID: id}})
	expectEvent(t, next, FrameSessionIdle)
	expectEvent(t, next, FrameScoreResult)
	if got := receive(t, score.histories); !slices.Equal(got, []model.Message{{Role: "user", Content: "save once"}}) {
		t.Fatalf("retry score: %+v", got)
	}
	_, ended := dialControl(t, url)
	if ended.Status != "idle" || !slices.Equal(ended.Messages, []SnapshotMessage{{"user", "save once"}}) {
		t.Fatalf("after retry: %+v", ended)
	}
}

func TestTransportFinalizationASRFailureOnlyInvalidatesCaller(t *testing.T) {
	for _, mode := range []string{"pcm", "opus"} {
		t.Run(mode, func(t *testing.T) {
			url := voiceServer(t, mode, rejectedSpeech{}, fakeLLM{}, fakeTTS{}, nil)
			conn, _ := connectVoice(t, url)
			startTestSession(t, conn)
			observer, _ := connectVoice(t, url)
			// No trailing silence. Only ending the session starts recognition.
			sendVoice(t, conn, mode, 6, 0)
			sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
			id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
			expectEvent(t, observer, FrameSessionStatus)
			failure := expectEvent(t, conn, FrameError).Data.(map[string]any)
			if failure["kind"] != "asr" || failure["session_id"] != id || failure["message"] != "请求失败，请检查服务商配置和响应格式后重试" {
				t.Fatalf("wrong recognition error: %+v", failure)
			}
			for _, page := range []*websocket.Conn{conn, observer} {
				ended := expectEvent(t, page, FrameSessionIdle).Data.(map[string]any)
				missing := ended["finalization"].(map[string]any)["missing"].([]any)
				if len(missing) != 1 || missing[0].(map[string]any)["reason"] != "recognition_failed" || len(ended["messages"].([]any)) != 0 {
					t.Fatalf("wrong finalization: %+v", ended)
				}
			}
		})
	}
}

func TestTransportFinalizationWithoutAnyUsableAnswer(t *testing.T) {
	for _, mode := range []string{"pcm", "opus"} {
		t.Run(mode, func(t *testing.T) {
			asr := newHeldASR()
			scorer := &countingScoringLLM{}
			url := voiceServer(t, mode, asr, fakeLLM{}, fakeTTS{}, analysis.NewScorer(scorer, nil))
			conn, _ := connectVoice(t, url)
			startTestSession(t, conn)
			sendVoice(t, conn, mode, 5, 0)
			sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
			id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
			sendEnvelope(t, conn, Envelope{Type: FrameScoreRerun, Data: map[string]any{"session_id": id, "score_attempt": 0}})
			if e := expectEvent(t, conn, FrameError).Data.(map[string]any); e["kind"] != "score_request" || e["session_id"] != id || e["message"] != "会话尚未收尾完成" {
				t.Fatal("rerun accepted during finalization")
			}
			sendEnvelope(t, conn, Envelope{Type: FrameSessionRetake, Data: map[string]any{"opening_mode": "text"}})
			if e := expectEvent(t, conn, FrameError).Data.(map[string]any); e["kind"] != "retake" || e["message"] != "已有进行中或收尾中的会话，请结束本场后再重练。" {
				t.Fatal("retake did not respect finalization")
			}
			receive(t, asr.requests) <- "  "
			idle := expectEvent(t, conn, FrameSessionIdle)
			if idle.Data.(map[string]any)["scoring"] != false {
				t.Fatalf("a missing last utterance alone needs no score: %+v", idle)
			}
			sendEnvelope(t, conn, Envelope{Type: FrameScoreRerun})
			rejected := expectEvent(t, conn, FrameError)
			if rejected.Data.(map[string]any)["kind"] != "no_answers" || scorer.calls.Load() != 0 {
				t.Fatalf("unexpected score attempt: %+v", rejected)
			}
			_, snapshot := connectVoice(t, url)
			if snapshot.Finalization == nil || len(snapshot.Finalization.Missing) != 1 || snapshot.Finalization.Missing[0].Reason != "empty_transcript" || len(snapshot.Messages) != 0 {
				t.Fatalf("lost missing reason: %+v", snapshot)
			}
		})
	}
}

// A busy database can reject the very first write. Restart must still know
// that the user has already ended this session, including after a pure text turn.
func TestTransportFinalizationRestartAfterInitialWriteFailure(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	conn, _ := dialControl(t, f.server(t, nil))
	startTestSession(t, conn)
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "before failure"}})
	expectEvent(t, conn, FrameChatAccepted)
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
	db, err := sql.Open("sqlite", f.dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
	conn.CloseNow()
	f.closeStore()
	if _, err := db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	f.openStore(t)
	_, snap := dialControl(t, f.server(t, nil))
	if snap.SessionID != id || snap.Status != StatusIdle || snap.Control || len(snap.Messages) != 2 || snap.Finalization == nil {
		t.Fatalf("end request lost on restart: %+v", snap)
	}
}

func TestTransportFinalizationOrdersInputsAfterReconnect(t *testing.T) {
	for _, mode := range []string{"opus", "pcm"} {
		t.Run(mode, func(t *testing.T) {
			asr := newHeldASR()
			score := captureLLM{make(chan []model.Message, 2), `{"overall":88,"dimensions":[]}`}
			url := voiceServer(t, mode, asr, fakeLLM{}, fakeTTS{}, analysis.NewScorer(score, nil))
			conn, _ := connectVoice(t, url)
			startTestSession(t, conn)
			sendVoice(t, conn, mode, 5, 5)
			first := receive(t, asr.requests)
			sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "middle"}})
			sendVoice(t, conn, mode, 5, 0)
			sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
			id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
			receive(t, asr.requests) <- "last"
			expectEvent(t, conn, FrameSessionStatus)
			conn.CloseNow()
			next, snap := connectVoice(t, url)
			if snap.Status != StatusFinalizing || snap.Control || snap.SessionID != id || snap.Finalization == nil || snap.Finalization.Total != 3 || snap.Finalization.Pending != 1 {
				t.Fatalf("lost progress: %+v", snap)
			}
			first <- "first"
			idle := expectEvent(t, next, FrameSessionIdle)
			if sessionIDOf(t, idle) != id {
				t.Fatal("wrong session ended")
			}
			expectEvent(t, next, FrameScoreResult)
			want := []model.Message{{Role: "user", Content: "first"}, {Role: "user", Content: "middle"}, {Role: "user", Content: "last"}}
			if got := receive(t, score.histories); !slices.Equal(got, want) {
				t.Fatalf("wrong transcript: %+v", got)
			}
			startTestSession(t, next)
			sendEnvelope(t, next, Envelope{Type: FrameSessionEnd, Data: SessionRef{SessionID: id}})
			expectReadOnlyError(t, next)
			sendEnvelope(t, next, Envelope{Type: FrameSessionStart})
			ev := expectEvent(t, next, FrameSessionStatus)
			if !controlOf(t, ev) || sessionIDOf(t, ev) == id || len(score.histories) != 0 {
				t.Fatalf("late end changed B or scored twice: %+v", ev)
			}
		})
	}
}

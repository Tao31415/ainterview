package transport

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/model"
)

type rejectedSpeech struct{}

func (rejectedSpeech) Transcribe(context.Context, []byte) (string, error) {
	return "", errors.New("rejected")
}

func TestTransportRecognitionErrorFollowsGapWrite(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	f.asr = rejectedSpeech{}
	conn, _ := dialControl(t, f.server(t, nil))
	startTestSession(t, conn)

	// A second writer makes the save attempt observable on the wire.
	// A client may reconnect immediately on seeing the provider error.
	db, err := sql.Open("sqlite", f.dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	sendVoice(t, conn, "pcm", 6, 5)
	save := expectEvent(t, conn, FrameError).Data.(map[string]any)
	if save["message"] != "暂时无法保存缺失原因，请检查本机存储。" {
		t.Fatalf("expected a gap write before the recognition error: %+v", save)
	}
	if _, err := db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if failure := expectEvent(t, conn, FrameError).Data.(map[string]any); failure["kind"] != "asr" {
		t.Fatal(failure)
	}
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	expectEvent(t, conn, FrameSessionIdle)
}

func TestTransportScoreRemembersMissingSpeechBeforeEnd(t *testing.T) {
	for _, mode := range []string{"pcm", "opus"} {
		t.Run(mode, func(t *testing.T) {
			score := captureLLM{make(chan []model.Message, 1), `{"overall":75}`}
			url := voiceServer(t, mode, rejectedSpeech{}, fakeLLM{}, fakeTTS{}, analysis.NewScorer(score, nil))
			conn, _ := connectVoice(t, url)
			startTestSession(t, conn)
			sendVoice(t, conn, mode, 6, 5)
			if e := expectEvent(t, conn, FrameError); e.Data.(map[string]any)["kind"] != "asr" {
				t.Fatal("wrong provider")
			}
			conn.CloseNow()
			next, _ := connectVoice(t, url)
			sendEnvelope(t, next, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "available", TextOnly: true}})
			expectEvent(t, next, FrameChatAccepted)
			for readEnvelope(t, next).Type != FrameLLMEnd {
			}
			sendEnvelope(t, next, Envelope{Type: FrameSessionEnd})
			expectEvent(t, next, FrameSessionIdle)
			expectEvent(t, next, FrameScoreResult)
			_, ended := connectVoice(t, url)
			if ended.Finalization == nil || len(ended.Finalization.Missing) != 1 || ended.Finalization.Missing[0].Reason != "recognition_failed" {
				t.Fatalf("lost missing reason: %+v", ended.Finalization)
			}
			want := []model.Message{{Role: "user", Content: "available"}, {Role: "assistant", Content: "Hello, world"}}
			if got := receive(t, score.histories); !slices.Equal(got, want) {
				t.Fatalf("unexpected material: %+v", got)
			}
		})
	}
}

func TestTransportScoreSkipsInterviewerOnly(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	if _, err := f.store.StartSession(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveMessage("assistant", "opening question"); err != nil {
		t.Fatal(err)
	}
	llm := &countingScoringLLM{}
	conn, snapshot := dialControl(t, f.server(t, analysis.NewScorer(llm, nil)))
	if len(snapshot.Messages) != 1 || !snapshot.Control {
		t.Fatal("missing opening question")
	}
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	ended := expectEvent(t, conn, FrameSessionIdle)
	if ended.Data.(map[string]any)["score_status"] != "skipped" {
		t.Fatal("expected skip")
	}
	sendEnvelope(t, conn, Envelope{Type: FrameScoreRerun})
	expectEvent(t, conn, FrameError)
	if llm.calls.Load() != 0 {
		t.Fatal("interviewer messages are not answers")
	}
}

func TestTransportScoreRetryAfterInterruptedProcess(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	held := concurrentScoring{make(chan []model.Message, 1), make(chan struct{})}
	defer close(held.release)
	conn, _ := dialControl(t, f.server(t, analysis.NewScorer(held, nil)))
	startTestSession(t, conn)
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "A", TextOnly: true}})
	expectEvent(t, conn, FrameChatAccepted)
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	id := sessionIDOf(t, expectEvent(t, conn, FrameSessionIdle))
	material := receive(t, held.started)
	conn.CloseNow()
	f.closeStore()
	f.openStore(t)
	scorer := captureLLM{make(chan []model.Message, 2), `{"overall":76}`}
	next, snap := dialControl(t, f.server(t, analysis.NewScorer(scorer, nil)))
	if snap.Status != StatusIdle || snap.SessionID != id {
		t.Fatal("unexpected restored session")
	}
	sendEnvelope(t, next, Envelope{Type: FrameScoreRetry, Data: map[string]any{"session_id": id, "score_attempt": 1}})
	expectEvent(t, next, FrameScoreStatus)
	if got := sessionIDOf(t, expectEvent(t, next, FrameScoreResult)); got != id {
		t.Fatal("retry session changed")
	}
	if got := receive(t, scorer.histories); !slices.Equal(got, material) || len(scorer.histories) != 0 {
		t.Fatal("retry did not reuse the original transcript once")
	}
}

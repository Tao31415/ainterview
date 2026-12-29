package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

type controlFixture struct {
	dir   string
	llm   *captureLLM
	asr   model.ASR
	tts   model.TTS
	store *storage.Store
}

func newControlFixture(t *testing.T) *controlFixture {
	t.Helper()
	f := &controlFixture{
		dir: t.TempDir(),
		llm: &captureLLM{make(chan []model.Message, 16), "interviewer reply"},
		asr: fakeASR{"spoken"},
		tts: fakeTTS{},
	}
	f.openStore(t)
	return f
}

func (f *controlFixture) openStore(t *testing.T) {
	t.Helper()
	store, err := storage.NewStore(f.dir+"/test.db", f.dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	f.store = store
}

func (f *controlFixture) closeStore() {
	if f.store != nil {
		_ = f.store.Close()
		f.store = nil
	}
}

func (f *controlFixture) server(t *testing.T, scorer *analysis.Scorer) string {
	t.Helper()
	sess := session.NewSession(0)
	if id := f.store.SessionID(); id != "" {
		msgs, err := f.store.Messages(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			sess.AddMessage(m.Role, m.Content)
		}
	}
	server := NewServer(
		&model.Providers{LLM: f.llm, ASR: f.asr, TTS: f.tts},
		NewConversation(sess, f.store),
		interview.Constraint{},
		scorer,
		testVADConfig(),
		24000,
	)
	srv := httptest.NewServer(http.HandlerFunc(server.Handle))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?audio=pcm"
}

func dialControl(t *testing.T, url string) (*websocket.Conn, SessionSnapshotData) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	expectEvent(t, conn, FrameHello)
	return conn, readSnapshot(t, conn)
}

func sessionIDOf(t *testing.T, env Envelope) string {
	t.Helper()
	id, ok := env.Data.(map[string]any)["session_id"].(string)
	if !ok || id == "" {
		t.Fatalf("missing session_id in %+v", env)
	}
	return id
}

func controlOf(t *testing.T, env Envelope) bool {
	t.Helper()
	control, ok := env.Data.(map[string]any)["control"].(bool)
	if !ok {
		t.Fatalf("missing control flag in %+v", env)
	}
	return control
}

func expectReadOnlyError(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	env := expectEvent(t, conn, FrameError)
	payload := env.Data.(map[string]any)
	if payload["kind"] != "readonly" {
		t.Fatalf("expected readonly error, got %+v", env)
	}
}

func assertNoASR(t *testing.T, asr observedASR) {
	t.Helper()
	select {
	case n := <-asr.requests:
		t.Fatalf("rejected audio was transcribed (%d bytes)", n)
	default:
	}
}

func TestTransportSingleControllerOnConcurrentStarts(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	url := f.server(t, nil)

	// A page connecting after the first start legitimately sees an active
	// snapshot. Finish both handshakes before racing the start commands.
	var pages [2]*websocket.Conn
	for i := range pages {
		conn, snapshot := dialControl(t, url)
		if snapshot.Status != StatusIdle || snapshot.Control || snapshot.SessionID != "" {
			t.Fatalf("expected idle read-only snapshot, got %+v", snapshot)
		}
		pages[i] = conn
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := make(chan struct{})
	writes := make(chan error, len(pages))
	for _, page := range pages {
		go func() {
			<-start
			writes <- wsjson.Write(ctx, page, Envelope{Type: FrameSessionStart})
		}()
	}
	close(start)
	for range pages {
		if err := <-writes; err != nil {
			t.Fatal(err)
		}
	}

	first := expectEvent(t, pages[0], FrameSessionStatus)
	second := expectEvent(t, pages[1], FrameSessionStatus)
	id := sessionIDOf(t, first)
	if sessionIDOf(t, second) != id || controlOf(t, first) == controlOf(t, second) {
		t.Fatalf("expected one session and one controller, got %+v %+v", first, second)
	}
	// The first status for the other page is the winner's broadcast. Also
	// check its own start response so the broadcast cannot mask a second grant.
	readonly := pages[0]
	if controlOf(t, first) {
		readonly = pages[1]
	}
	reply := expectEvent(t, readonly, FrameSessionStatus)
	if sessionIDOf(t, reply) != id || controlOf(t, reply) {
		t.Fatalf("concurrent start changed session or control: %+v", reply)
	}
	if f.store.SessionID() != id {
		t.Fatalf("expected one active session %s, got %s", id, f.store.SessionID())
	}
}

func TestTransportControlPageAndReadOnlyPage(t *testing.T) {
	for _, mode := range []string{"opus", "pcm"} {
		t.Run(mode, func(t *testing.T) {
			f := newControlFixture(t)
			observed := observedASR{make(chan int, 4)}
			f.asr = observed
			url := strings.TrimSuffix(f.server(t, nil), "?audio=pcm") + "?audio=" + mode

			a, _ := dialControl(t, url)
			sendEnvelope(t, a, Envelope{Type: FrameSessionStart})
			status := expectEvent(t, a, FrameSessionStatus)
			id := sessionIDOf(t, status)
			if !controlOf(t, status) {
				t.Fatal("first controller did not receive control")
			}

			sendEnvelope(t, a, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "controller first"}})
			expectEvent(t, a, FrameChatAccepted)
			expectEvent(t, a, FrameLLMDelta)
			expectEvent(t, a, FrameLLMEnd)

			// A second page sees the active session as occupied.
			b, snapshot := dialControl(t, url)
			if snapshot.Status != StatusActive || snapshot.SessionID != id || snapshot.Control || len(snapshot.Messages) != 2 {
				t.Fatalf("unexpected occupied snapshot: %+v", snapshot)
			}
			sendEnvelope(t, b, Envelope{Type: FrameSessionStart})
			occupied := expectEvent(t, b, FrameSessionStatus)
			if sessionIDOf(t, occupied) != id || controlOf(t, occupied) {
				t.Fatalf("expected occupied status without control, got %+v", occupied)
			}

			// Repeated start on the controller keeps the same ID and transcript.
			sendEnvelope(t, a, Envelope{Type: FrameSessionStart})
			again := expectEvent(t, a, FrameSessionStatus)
			if sessionIDOf(t, again) != id || !controlOf(t, again) {
				t.Fatalf("controller repeat start lost session: %+v", again)
			}
			if seen := expectEvent(t, b, FrameSessionStatus); sessionIDOf(t, seen) != id || controlOf(t, seen) {
				t.Fatalf("read-only page did not stay in sync: %+v", seen)
			}

			// Read-only page cannot speak, send audio or end the session.
			sendEnvelope(t, b, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "from readonly"}})
			expectReadOnlyError(t, b)
			sendEnvelope(t, b, Envelope{Type: FrameSessionEnd})
			expectReadOnlyError(t, b)
			if err := b.Write(t.Context(), websocket.MessageBinary, pcmBytes(testSpeechSamples())); err != nil {
				t.Fatal(err)
			}
			expectReadOnlyError(t, b)
			assertNoASR(t, observed)
			if f.store.SessionID() != id {
				t.Fatalf("read-only end closed the session: %s", f.store.SessionID())
			}
			msgs, err := f.store.Messages(id)
			if err != nil {
				t.Fatal(err)
			}
			if len(msgs) != 2 || msgs[0].Content != "controller first" || msgs[1].Content != "interviewer reply" {
				t.Fatalf("read-only input changed history: %+v", msgs)
			}
			audio, err := readOptionalFile(f.store.AudioPath(id))
			if err != nil {
				t.Fatal(err)
			}
			if len(audio) != 0 {
				t.Fatalf("read-only audio was persisted: %d bytes", len(audio))
			}

			// The controller's next turn has no trace of rejected input.
			sendEnvelope(t, a, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "controller second"}})
			expectEvent(t, a, FrameChatAccepted)
			expectEvent(t, a, FrameLLMDelta)
			expectEvent(t, a, FrameLLMEnd)
			want := []model.Message{
				{Role: "user", Content: "controller first"},
				{Role: "assistant", Content: "interviewer reply"},
				{Role: "user", Content: "controller second"},
			}
			if got := receive(t, f.llm.histories); !slices.Equal(got, want[:1]) {
				t.Fatalf("first turn context: %+v", got)
			}
			if got := receive(t, f.llm.histories); !slices.Equal(got, want) {
				t.Fatalf("context after rejected input: %+v, want %+v", got, want)
			}
		})
	}
}

func readOptionalFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

func TestTransportRecoveryAndStalePageCommands(t *testing.T) {
	f := newControlFixture(t)
	observed := observedASR{make(chan int, 4)}
	f.asr = observed
	url := f.server(t, nil)

	a, _ := dialControl(t, url)
	sendEnvelope(t, a, Envelope{Type: FrameSessionStart})
	id := sessionIDOf(t, expectEvent(t, a, FrameSessionStatus))
	sendEnvelope(t, a, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "A1"}})
	expectEvent(t, a, FrameChatAccepted)
	expectEvent(t, a, FrameLLMDelta)
	expectEvent(t, a, FrameLLMEnd)
	receive(t, f.llm.histories)

	// A's connection fails; B recovers the same session as its sole controller.
	a.CloseNow()
	b, snapshot := dialControl(t, url)
	if snapshot.Status != StatusActive || snapshot.SessionID != id || !snapshot.Control || len(snapshot.Messages) != 2 {
		t.Fatalf("expected recovered active session, got %+v", snapshot)
	}

	// The stale page reconnects as read-only; its late input and end cannot write.
	stale, staleSnapshot := dialControl(t, url)
	if staleSnapshot.Status != StatusActive || staleSnapshot.SessionID != id || staleSnapshot.Control {
		t.Fatalf("stale page must be read-only, got %+v", staleSnapshot)
	}
	sendEnvelope(t, stale, Envelope{Type: FrameSessionStart})
	if occupied := expectEvent(t, stale, FrameSessionStatus); sessionIDOf(t, occupied) != id || controlOf(t, occupied) {
		t.Fatalf("expected occupied status for stale page, got %+v", occupied)
	}
	sendEnvelope(t, stale, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "late stale"}})
	expectReadOnlyError(t, stale)
	sendEnvelope(t, stale, Envelope{Type: FrameSessionEnd})
	expectReadOnlyError(t, stale)
	if err := stale.Write(t.Context(), websocket.MessageBinary, pcmBytes(testSpeechSamples())); err != nil {
		t.Fatal(err)
	}
	expectReadOnlyError(t, stale)
	assertNoASR(t, observed)
	if f.store.SessionID() != id {
		t.Fatalf("stale end closed recovered session")
	}

	sendEnvelope(t, b, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "B1"}})
	expectEvent(t, b, FrameChatAccepted)
	expectEvent(t, b, FrameLLMDelta)
	expectEvent(t, b, FrameLLMEnd)
	want := []model.Message{{Role: "user", Content: "A1"}, {Role: "assistant", Content: "interviewer reply"}, {Role: "user", Content: "B1"}}
	if got := receive(t, f.llm.histories); !slices.Equal(got, want) {
		t.Fatalf("context after recovery: %+v, want %+v", got, want)
	}

	sendEnvelope(t, b, Envelope{Type: FrameSessionEnd})
	if idle := expectEvent(t, b, FrameSessionIdle); sessionIDOf(t, idle) != id {
		t.Fatalf("wrong ended session: %+v", idle)
	}
	if idle := expectEvent(t, stale, FrameSessionIdle); sessionIDOf(t, idle) != id || controlOf(t, idle) {
		t.Fatalf("read-only page did not see idle: %+v", idle)
	}

	// Starting after an end creates a fresh session; the ended one is not revived.
	sendEnvelope(t, b, Envelope{Type: FrameSessionStart})
	next := expectEvent(t, b, FrameSessionStatus)
	if nextID := sessionIDOf(t, next); nextID == id || !controlOf(t, next) {
		t.Fatalf("expected new controlled session, got %+v", next)
	}
	sendEnvelope(t, b, Envelope{Type: FrameSessionEnd})
	expectEvent(t, b, FrameSessionIdle)
	if f.store.SessionID() != "" {
		t.Fatalf("session still active after end")
	}
}

func TestTransportRestartKeepsOneControllerAndIdleAfterEnd(t *testing.T) {
	f := newControlFixture(t)
	scorer := analysis.NewScorer(scoringLLM{}, []interview.RubricDimension{{Name: "depth"}})
	url := f.server(t, scorer)

	a, _ := dialControl(t, url)
	sendEnvelope(t, a, Envelope{Type: FrameSessionStart})
	id := sessionIDOf(t, expectEvent(t, a, FrameSessionStatus))
	sendEnvelope(t, a, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "before restart"}})
	expectEvent(t, a, FrameChatAccepted)
	expectEvent(t, a, FrameLLMDelta)
	expectEvent(t, a, FrameLLMEnd)
	a.CloseNow()

	// Core restart: reopen the same data directory and rebuild the conversation.
	f.closeStore()
	f.openStore(t)
	t.Cleanup(f.closeStore)
	restarted := f.server(t, scorer)

	first, snapshot := dialControl(t, restarted)
	if snapshot.Status != StatusActive || snapshot.SessionID != id || !snapshot.Control || len(snapshot.Messages) != 2 {
		t.Fatalf("expected controlled active snapshot after restart, got %+v", snapshot)
	}
	second, secondSnapshot := dialControl(t, restarted)
	if secondSnapshot.Status != StatusActive || secondSnapshot.SessionID != id || secondSnapshot.Control || len(secondSnapshot.Messages) != 2 {
		t.Fatalf("expected read-only active snapshot after restart, got %+v", secondSnapshot)
	}
	sendEnvelope(t, second, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "blocked"}})
	expectReadOnlyError(t, second)
	sendEnvelope(t, second, Envelope{Type: FrameSessionEnd})
	expectReadOnlyError(t, second)

	sendEnvelope(t, first, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "after restart"}})
	expectEvent(t, first, FrameChatAccepted)
	expectEvent(t, first, FrameLLMDelta)
	expectEvent(t, first, FrameLLMEnd)
	sendEnvelope(t, first, Envelope{Type: FrameSessionEnd})
	for _, kind := range []FrameType{FrameSessionIdle, FrameScoreResult} {
		if env := expectEvent(t, first, kind); sessionIDOf(t, env) != id {
			t.Fatalf("wrong session in %s: %+v", kind, env)
		}
	}
	if idle := expectEvent(t, second, FrameSessionIdle); sessionIDOf(t, idle) != id {
		t.Fatalf("read-only page missed idle: %+v", idle)
	}
	first.CloseNow()
	second.CloseNow()

	// A second restart stays idle with the ended transcript, no control, no revival.
	f.closeStore()
	f.openStore(t)
	t.Cleanup(f.closeStore)
	again := f.server(t, scorer)
	idleConn, idleSnapshot := dialControl(t, again)
	if idleSnapshot.Status != StatusIdle || idleSnapshot.SessionID != id || idleSnapshot.Control || len(idleSnapshot.Messages) != 4 {
		t.Fatalf("expected idle ended snapshot after restart, got %+v", idleSnapshot)
	}
	if f.store.SessionID() != "" {
		t.Fatalf("restart revived an active session")
	}
	sendEnvelope(t, idleConn, Envelope{Type: FrameSessionEnd})
	if env := expectEvent(t, idleConn, FrameError); env.Data.(map[string]any)["kind"] != "readonly" {
		t.Fatalf("expected idle end rejection, got %+v", env)
	}
}

func TestPlaybackModeIsFrozenAtStart(t *testing.T) {
	f := newControlFixture(t)
	defer f.closeStore()
	c := NewConversation(session.NewSession(0), f.store)
	s := NewServer(&model.Providers{}, c, interview.Constraint{}, nil, testVADConfig(), 24000)
	srv := httptest.NewServer(http.HandlerFunc(s.Handle))
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _ := dialControl(t, url)
	c.SetPlaybackMode("sentence")
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	start := expectEvent(t, conn, FrameSessionStatus)
	id := sessionIDOf(t, start)
	if start.Data.(map[string]any)["playback_mode"] != "sentence" {
		t.Fatal(start)
	}
	c.SetPlaybackMode("whole")
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	if got := expectEvent(t, conn, FrameSessionStatus); got.Data.(map[string]any)["playback_mode"] != "sentence" {
		t.Fatal(got)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	srv.Close()
	f.closeStore()
	f.openStore(t)
	next, snapshot := dialControl(t, f.server(t, nil))
	if snapshot.SessionID != id || snapshot.PlaybackMode != "sentence" {
		t.Fatal(snapshot)
	}
	sendEnvelope(t, next, Envelope{Type: FrameSessionEnd})
	expectEvent(t, next, FrameSessionIdle)
	sendEnvelope(t, next, Envelope{Type: FrameSessionStart})
	if got := expectEvent(t, next, FrameSessionStatus); got.Data.(map[string]any)["playback_mode"] != "whole" {
		t.Fatal(got)
	}
	if mode, err := f.store.PlaybackMode(id); err != nil || mode != "sentence" {
		t.Fatal(mode, err)
	}
}

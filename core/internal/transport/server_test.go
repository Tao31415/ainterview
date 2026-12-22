package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// fakeLLM stands in for a real provider, streaming fixed fragments.
type fakeLLM struct{}

func (fakeLLM) StreamChat(_ context.Context, _ string, _ []model.Message, onDelta func(string) error) error {
	for _, frag := range []string{"Hello", ", ", "world"} {
		if err := onDelta(frag); err != nil {
			return err
		}
	}
	return nil
}

func newTestServer(t *testing.T) *websocket.Conn {
	t.Helper()
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, session.NewSession(0), store, interview.Constraint{}, nil).Handle))
	t.Cleanup(srv.Close)

	url := "ws" + srv.URL[len("http"):] + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	return conn
}

func newTestStore(t *testing.T) *storage.Store {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func readEnvelope(t *testing.T, conn *websocket.Conn) Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	return env
}

func sendEnvelope(t *testing.T, conn *websocket.Conn, env Envelope) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

func TestTransportHandshakeAndControlFrames(t *testing.T) {
	conn := newTestServer(t)

	hello := readEnvelope(t, conn)
	if hello.Type != FrameHello {
		t.Fatalf("expected hello frame, got %s", hello.Type)
	}

	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	status := readEnvelope(t, conn)
	if status.Type != FrameSessionStatus {
		t.Fatalf("expected session.status frame, got %s", status.Type)
	}
	payload, ok := status.Data.(map[string]any)
	if !ok || payload["status"] != StatusActive {
		t.Fatalf("expected session.status active, got %v", status.Data)
	}

	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	idle := readEnvelope(t, conn)
	if idle.Type != FrameSessionIdle {
		t.Fatalf("expected session.idle frame, got %s", idle.Type)
	}
}

func TestTransportUnknownFrameReturnsError(t *testing.T) {
	conn := newTestServer(t)
	_ = readEnvelope(t, conn) // hello

	sendEnvelope(t, conn, Envelope{Type: FrameType("bogus")})
	errFrame := readEnvelope(t, conn)
	if errFrame.Type != FrameError {
		t.Fatalf("expected error frame, got %s", errFrame.Type)
	}
}

func TestTransportBinaryAudioLoopback(t *testing.T) {
	conn := newTestServer(t)
	_ = readEnvelope(t, conn) // hello

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Low-amplitude chunk (silence) so VAD does not emit a barge-in; this test
	// verifies the audio loopback path only.
	chunk := []byte{0x01, 0x00, 0x01, 0x00}
	if err := conn.Write(ctx, websocket.MessageBinary, chunk); err != nil {
		t.Fatalf("write binary audio: %v", err)
	}

	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read downlink audio: %v", err)
	}
	if !bytes.Equal(data, chunk) {
		t.Fatalf("expected echoed audio chunk, got %v", data)
	}
}

func TestTransportBargeInOnSpeechAudio(t *testing.T) {
	conn := newTestServer(t)
	_ = readEnvelope(t, conn) // hello

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// High-amplitude PCM chunk = speech onset.
	speech := []byte{
		0x10, 0x27, 0x10, 0x27, 0x10, 0x27, 0x10, 0x27, // 10000, 10000, 10000, 10000
	}
	if err := conn.Write(ctx, websocket.MessageBinary, speech); err != nil {
		t.Fatalf("write speech audio: %v", err)
	}

	// The server emits the barge-in event first, then the echoed downlink audio.
	for i := 0; i < 2; i++ {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read frame %d: %v", i, err)
		}
		if typ == websocket.MessageText {
			var env Envelope
			if err := json.Unmarshal(data, &env); err != nil {
				t.Fatalf("unmarshal frame %d: %v", i, err)
			}
			if i != 0 || env.Type != FrameBargeIn {
				t.Fatalf("frame %d: expected barge-in first, got %s", i, env.Type)
			}
		} else {
			if i != 1 {
				t.Fatalf("frame %d: expected downlink audio second, got binary", i)
			}
			if !bytes.Equal(data, speech) {
				t.Fatalf("expected echoed audio chunk, got %v", data)
			}
		}
	}
}

func TestTransportChatStreamsLLM(t *testing.T) {
	conn := newTestServer(t)
	_ = readEnvelope(t, conn) // hello

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "hi"}})

	var deltas []string
	for {
		env := readEnvelope(t, conn)
		switch env.Type {
		case FrameLLMEnd:
			if got := strings.Join(deltas, ""); got != "Hello, world" {
				t.Fatalf("expected streamed 'Hello, world', got %q", got)
			}
			return
		case FrameLLMDelta:
			payload, ok := env.Data.(map[string]any)
			if !ok {
				t.Fatalf("expected delta payload, got %v", env.Data)
			}
			deltas = append(deltas, payload["text"].(string))
		case FrameError:
			t.Fatalf("unexpected error frame: %v", env.Data)
		}
	}
}

// recordingLLM captures the message history it receives.
type recordingLLM struct {
	lastSystem   string
	lastMessages []model.Message
}

func (r *recordingLLM) StreamChat(_ context.Context, system string, messages []model.Message, onDelta func(string) error) error {
	r.lastSystem = system
	r.lastMessages = messages
	return onDelta("ok")
}

func TestTransportChatUsesInterviewConstraintPrompt(t *testing.T) {
	llm := &recordingLLM{}
	constraint := interview.Constraint{
		Persona: "You are a rigorous technical interviewer.",
		Rubric: []interview.RubricDimension{
			{Name: "depth", Weight: 0.6, Criteria: "deep understanding"},
		},
		QuestionBank: []string{"Explain your hardest project."},
	}
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(llm, session.NewSession(0), store, constraint, nil).Handle))
	t.Cleanup(srv.Close)

	url := "ws" + srv.URL[len("http"):] + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, conn) // hello

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "hi"}})
	for {
		if env := readEnvelope(t, conn); env.Type == FrameLLMEnd {
			break
		}
	}

	if !strings.Contains(llm.lastSystem, "rigorous technical interviewer") {
		t.Fatalf("expected persona in system prompt, got:\n%s", llm.lastSystem)
	}
	if !strings.Contains(llm.lastSystem, "depth") {
		t.Fatalf("expected rubric in system prompt, got:\n%s", llm.lastSystem)
	}
	if !strings.Contains(llm.lastSystem, "Explain your hardest project.") {
		t.Fatalf("expected question bank in system prompt, got:\n%s", llm.lastSystem)
	}
}

func TestTransportChatUsesSessionContext(t *testing.T) {
	llm := &recordingLLM{}
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(llm, session.NewSession(0), store, interview.Constraint{}, nil).Handle))
	t.Cleanup(srv.Close)

	url := "ws" + srv.URL[len("http"):] + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, conn) // hello

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "first"}})
	for {
		if env := readEnvelope(t, conn); env.Type == FrameLLMEnd {
			break
		}
	}

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "second"}})
	for {
		if env := readEnvelope(t, conn); env.Type == FrameLLMEnd {
			break
		}
	}

	// Second turn should carry the first turn's user + assistant messages.
	want := []model.Message{
		{Role: "user", Content: "first"},
		{Role: "assistant", Content: "ok"},
		{Role: "user", Content: "second"},
	}
	if len(llm.lastMessages) != len(want) {
		t.Fatalf("expected %d messages in context, got %d: %v", len(want), len(llm.lastMessages), llm.lastMessages)
	}
	for i := range want {
		if llm.lastMessages[i] != want[i] {
			t.Fatalf("message %d: expected %v, got %v", i, want[i], llm.lastMessages[i])
		}
	}
}

func TestTransportPersistsChatAndAudio(t *testing.T) {
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, session.NewSession(0), store, interview.Constraint{}, nil).Handle))
	t.Cleanup(srv.Close)

	url := "ws" + srv.URL[len("http"):] + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, conn) // hello

	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	_ = readEnvelope(t, conn) // session.status

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "hi"}})
	for {
		if env := readEnvelope(t, conn); env.Type == FrameLLMEnd {
			break
		}
	}

	// Low-amplitude audio chunk (silence) to avoid barge-in.
	chunk := []byte{0x01, 0x00, 0x01, 0x00}
	if err := conn.Write(ctx, websocket.MessageBinary, chunk); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	if _, _, err := conn.Read(ctx); err != nil { // echoed downlink audio
		t.Fatalf("read downlink audio: %v", err)
	}

	id := store.SessionID()
	if id == "" {
		t.Fatalf("expected an active session ID")
	}
	msgs, err := store.Messages(id)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(msgs) != 2 || msgs[0].Content != "hi" || msgs[1].Content != "Hello, world" {
		t.Fatalf("unexpected persisted messages: %+v", msgs)
	}

	audio, err := os.ReadFile(store.AudioPath(id))
	if err != nil {
		t.Fatalf("read audio: %v", err)
	}
	if !bytes.Equal(audio, chunk) {
		t.Fatalf("expected persisted audio chunk, got %v", audio)
	}
}

// scoringLLM returns a fixed JSON score for the scorer.
type scoringLLM struct{}

func (scoringLLM) StreamChat(_ context.Context, _ string, _ []model.Message, onDelta func(string) error) error {
	err := onDelta(`{"overall": 90, "dimensions": [{"name": "depth", "score": 90}]}`)
	return err
}

func TestTransportScoresSessionOnEnd(t *testing.T) {
	store := newTestStore(t)
	scorer := analysis.NewScorer(scoringLLM{}, nil)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, session.NewSession(0), store, interview.Constraint{}, scorer).Handle))
	t.Cleanup(srv.Close)

	url := "ws" + srv.URL[len("http"):] + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, conn) // hello

	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	_ = readEnvelope(t, conn) // session.status
	id := store.SessionID()
	if id == "" {
		t.Fatalf("expected active session ID")
	}

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "hi"}})
	for {
		if env := readEnvelope(t, conn); env.Type == FrameLLMEnd {
			break
		}
	}

	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	_ = readEnvelope(t, conn) // session.idle

	// Scoring runs asynchronously; poll for the persisted score.
	deadline := time.Now().Add(3 * time.Second)
	var score storage.Score
	for time.Now().Before(deadline) {
		score, err = store.Score(id)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if score.Overall != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if score.Overall != 90 {
		t.Fatalf("expected overall score 90, got %+v", score)
	}
	if len(score.Dimensions) != 1 || score.Dimensions[0].Name != "depth" {
		t.Fatalf("unexpected dimensions: %+v", score.Dimensions)
	}
}

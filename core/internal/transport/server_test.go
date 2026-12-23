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
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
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

type fakeASR struct{ text string }

func (f fakeASR) Transcribe(_ context.Context, _ []byte) (string, error) {
	return f.text, nil
}

type fakeTTS struct{ audio []byte }

func (f fakeTTS) Synthesize(_ context.Context, _ string) ([]byte, error) {
	return f.audio, nil
}

func testVADConfig() config.VADConfig {
	return config.VADConfig{Threshold: 500, SilenceMS: 20, SampleRate: 16000}
}

func newTestServer(t *testing.T) *websocket.Conn {
	t.Helper()
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig()).Handle))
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
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		typ, data, err := conn.Read(ctx)
		cancel()
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		if typ != websocket.MessageText {
			continue
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		return env
	}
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

func TestTransportVoiceTurn(t *testing.T) {
	conn := newTestServer(t)
	_ = readEnvelope(t, conn) // hello

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	speech := []byte{
		0x10, 0x27, 0x10, 0x27, 0x10, 0x27, 0x10, 0x27,
	}
	if err := conn.Write(ctx, websocket.MessageBinary, speech); err != nil {
		t.Fatalf("write speech audio: %v", err)
	}
	if barge := readEnvelope(t, conn); barge.Type != FrameBargeIn {
		t.Fatalf("expected barge-in on speech onset, got %s", barge.Type)
	}

	// Enough silence (>= 20ms at 16kHz = 320 samples) ends the utterance.
	silence := make([]byte, 700)
	if err := conn.Write(ctx, websocket.MessageBinary, silence); err != nil {
		t.Fatalf("write silence audio: %v", err)
	}

	asr := readEnvelope(t, conn)
	if asr.Type != FrameAsrResult {
		t.Fatalf("expected asr.result, got %s", asr.Type)
	}
	asrPayload, ok := asr.Data.(map[string]any)
	if !ok || asrPayload["text"] != "hello voice" {
		t.Fatalf("expected transcript 'hello voice', got %v", asr.Data)
	}

	var deltas []string
	for {
		env := readEnvelope(t, conn)
		if env.Type == FrameLLMEnd {
			break
		}
		if env.Type == FrameLLMDelta {
			payload := env.Data.(map[string]any)
			deltas = append(deltas, payload["text"].(string))
		}
	}
	if got := strings.Join(deltas, ""); got != "Hello, world" {
		t.Fatalf("expected streamed 'Hello, world', got %q", got)
	}

	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read downlink audio: %v", err)
	}
	if !bytes.Equal(data, []byte{0xAA, 0xBB}) {
		t.Fatalf("expected TTS downlink audio, got %v", data)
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

	if env := readEnvelope(t, conn); env.Type != FrameBargeIn {
		t.Fatalf("expected barge-in on speech onset, got %s", env.Type)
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(llm, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, constraint, nil, testVADConfig()).Handle))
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(llm, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig()).Handle))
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig()).Handle))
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

	deadline := time.Now().Add(2 * time.Second)
	var audio []byte
	for time.Now().Before(deadline) {
		audio, err = os.ReadFile(store.AudioPath(id))
		if err == nil && bytes.Equal(audio, chunk) {
			break
		}
		time.Sleep(10 * time.Millisecond)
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, scorer, testVADConfig()).Handle))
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

// blockingTTS blocks until its context is cancelled, simulating an in-flight
// synthesis that a barge-in should abort.
type blockingTTS struct {
	started   chan struct{}
	cancelled chan struct{}
}

func (b *blockingTTS) Synthesize(ctx context.Context, _ string) ([]byte, error) {
	close(b.started)
	<-ctx.Done()
	close(b.cancelled)
	return nil, ctx.Err()
}

func TestTransportBargeInCancelsInFlightTTS(t *testing.T) {
	tts := &blockingTTS{started: make(chan struct{}), cancelled: make(chan struct{})}
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, tts, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig()).Handle))
	t.Cleanup(srv.Close)

	url := "ws" + srv.URL[len("http"):] + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, conn) // hello

	speech := []byte{0x10, 0x27, 0x10, 0x27, 0x10, 0x27, 0x10, 0x27}
	if err := conn.Write(ctx, websocket.MessageBinary, speech); err != nil {
		t.Fatalf("write speech: %v", err)
	}
	if env := readEnvelope(t, conn); env.Type != FrameBargeIn {
		t.Fatalf("expected initial barge-in, got %s", env.Type)
	}
	silence := make([]byte, 700)
	if err := conn.Write(ctx, websocket.MessageBinary, silence); err != nil {
		t.Fatalf("write silence: %v", err)
	}
	for {
		if env := readEnvelope(t, conn); env.Type == FrameLLMEnd {
			break
		}
	}
	select {
	case <-tts.started:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for TTS to start")
	}

	// A new speech onset while TTS is in flight triggers barge-in and cancels it.
	if err := conn.Write(ctx, websocket.MessageBinary, speech); err != nil {
		t.Fatalf("write barge-in speech: %v", err)
	}
	for {
		if env := readEnvelope(t, conn); env.Type == FrameBargeIn {
			break
		}
	}
	select {
	case <-tts.cancelled:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for TTS cancellation")
	}
}

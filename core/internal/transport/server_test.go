package transport

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/audio"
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

func testSpeechSamples() []int16 {
	out := make([]int16, audio.OpusFrameSamples)
	for i := range out {
		out[i] = int16(12000 * math.Sin(2*math.Pi*440*float64(i)/audio.OpusSampleRate))
	}
	return out
}

func pcmBytes(samples []int16) []byte {
	pcm := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(s))
	}
	return pcm
}

func pcmTone(samples, rate int) []byte {
	out := make([]int16, samples)
	for i := range out {
		out[i] = int16(12000 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
	}
	return pcmBytes(out)
}

func encodeOpusFrame(t *testing.T, samples []int16) []byte {
	t.Helper()
	pcm := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(s))
	}
	enc, err := audio.NewOpusEncoder()
	if err != nil {
		t.Fatalf("new opus encoder: %v", err)
	}
	packets, err := enc.Encode(pcm)
	if err != nil {
		t.Fatalf("encode opus: %v", err)
	}
	if len(packets) == 0 {
		t.Fatalf("expected at least one opus packet")
	}
	return packets[0]
}

func encodeOpusFrames(t *testing.T, frames [][]int16) [][]byte {
	t.Helper()
	enc, err := audio.NewOpusEncoder()
	if err != nil {
		t.Fatalf("new opus encoder: %v", err)
	}
	packets := make([][]byte, 0, len(frames))
	for _, samples := range frames {
		pcm := make([]byte, len(samples)*2)
		for i, s := range samples {
			binary.LittleEndian.PutUint16(pcm[i*2:], uint16(s))
		}
		batch, err := enc.Encode(pcm)
		if err != nil {
			t.Fatalf("encode opus: %v", err)
		}
		packets = append(packets, batch[0])
	}
	return packets
}

func decodeOpusPacket(t *testing.T, packet []byte, sampleRate int) []byte {
	t.Helper()
	dec, err := audio.NewOpusDecoder(sampleRate)
	if err != nil {
		t.Fatalf("new opus decoder: %v", err)
	}
	pcm, err := dec.Decode(packet)
	if err != nil {
		t.Fatalf("decode opus: %v", err)
	}
	return pcm
}

func newTestServer(t *testing.T) *websocket.Conn {
	t.Helper()
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
		if env.Type == FrameSessionSnapshot {
			continue
		}
		return env
	}
}

func readSnapshot(t *testing.T, conn *websocket.Conn) SessionSnapshotData {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("expected text snapshot frame, got binary")
	}
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if env.Type != FrameSessionSnapshot {
		t.Fatalf("expected session.snapshot, got %s", env.Type)
	}
	raw, _ := json.Marshal(env.Data)
	var snapshot SessionSnapshotData
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	return snapshot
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
	snapshot := readSnapshot(t, conn)
	if snapshot.Status != StatusIdle || snapshot.SessionID != "" || len(snapshot.Messages) != 0 {
		t.Fatalf("expected empty idle snapshot, got %+v", snapshot)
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

func TestTransportSnapshotRestoresActiveSession(t *testing.T) {
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
	t.Cleanup(srv.Close)
	url := "ws" + srv.URL[len("http"):] + "/ws"

	dial := func() *websocket.Conn {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		return conn
	}

	first := dial()
	_ = readEnvelope(t, first) // hello
	sendEnvelope(t, first, Envelope{Type: FrameSessionStart})
	_ = readEnvelope(t, first) // session.status
	id := store.SessionID()
	if id == "" {
		t.Fatalf("expected active session ID")
	}
	sendEnvelope(t, first, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "hi"}})
	for {
		if env := readEnvelope(t, first); env.Type == FrameLLMEnd {
			break
		}
	}
	first.Close(websocket.StatusNormalClosure, "")

	second := dial()
	t.Cleanup(func() { second.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, second) // hello
	snapshot := readSnapshot(t, second)
	if snapshot.Status != StatusActive || snapshot.SessionID != id {
		t.Fatalf("expected active snapshot for %s, got %+v", id, snapshot)
	}
	if len(snapshot.Messages) != 2 ||
		snapshot.Messages[0].Role != "user" || snapshot.Messages[0].Text != "hi" ||
		snapshot.Messages[1].Role != "assistant" || snapshot.Messages[1].Text != "Hello, world" {
		t.Fatalf("unexpected restored transcript: %+v", snapshot.Messages)
	}

	// Continuing after reconnect reuses the same active session.
	sendEnvelope(t, second, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "again"}})
	for {
		if env := readEnvelope(t, second); env.Type == FrameLLMEnd {
			break
		}
	}
	if store.SessionID() != id {
		t.Fatalf("expected reconnect to keep session %s, got %s", id, store.SessionID())
	}
}

func TestTransportSnapshotRestoresLatestEndedSession(t *testing.T) {
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
	t.Cleanup(srv.Close)
	url := "ws" + srv.URL[len("http"):] + "/ws"

	dial := func() *websocket.Conn {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		return conn
	}

	first := dial()
	_ = readEnvelope(t, first) // hello
	sendEnvelope(t, first, Envelope{Type: FrameSessionStart})
	_ = readEnvelope(t, first) // session.status
	id := store.SessionID()
	sendEnvelope(t, first, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "hi"}})
	for {
		if env := readEnvelope(t, first); env.Type == FrameLLMEnd {
			break
		}
	}
	sendEnvelope(t, first, Envelope{Type: FrameSessionEnd})
	_ = readEnvelope(t, first) // session.idle
	first.Close(websocket.StatusNormalClosure, "")

	second := dial()
	t.Cleanup(func() { second.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, second) // hello
	snapshot := readSnapshot(t, second)
	if snapshot.Status != StatusIdle || snapshot.SessionID != id {
		t.Fatalf("expected idle snapshot for %s, got %+v", id, snapshot)
	}
	if len(snapshot.Messages) != 2 || snapshot.Messages[1].Text != "Hello, world" {
		t.Fatalf("unexpected restored ended transcript: %+v", snapshot.Messages)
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

	silent := make([]int16, audio.OpusFrameSamples)
	frames := encodeOpusFrames(t, [][]int16{testSpeechSamples(), silent, silent, silent})
	if err := conn.Write(ctx, websocket.MessageBinary, frames[0]); err != nil {
		t.Fatalf("write speech audio: %v", err)
	}
	if barge := readEnvelope(t, conn); barge.Type != FrameBargeIn {
		t.Fatalf("expected barge-in on speech onset, got %s", barge.Type)
	}

	// Continuous silence Opus frames end the utterance once decoder ringing decays.
	for _, silence := range frames[1:] {
		if err := conn.Write(ctx, websocket.MessageBinary, silence); err != nil {
			t.Fatalf("write silence audio: %v", err)
		}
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
	pcm := decodeOpusPacket(t, data, audio.OpusSampleRate)
	if len(pcm) != audio.OpusFrameSamples*2 {
		t.Fatalf("expected one 20ms decoded Opus frame (%d bytes), got %d", audio.OpusFrameSamples*2, len(pcm))
	}
}

func TestTransportPCMVoiceTurn(t *testing.T) {
	store := newTestStore(t)
	ttsAudio := []byte{0xAA, 0xBB}
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello pcm"}, fakeTTS{ttsAudio}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
	t.Cleanup(srv.Close)

	url := "ws" + srv.URL[len("http"):] + "/ws?audio=pcm"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, conn) // hello

	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	if env := readEnvelope(t, conn); env.Type != FrameSessionStatus {
		t.Fatalf("expected session.status, got %s", env.Type)
	}

	speech := pcmBytes(testSpeechSamples())
	silent := pcmBytes(make([]int16, audio.OpusFrameSamples))
	if err := conn.Write(ctx, websocket.MessageBinary, speech); err != nil {
		t.Fatalf("write speech PCM: %v", err)
	}
	if barge := readEnvelope(t, conn); barge.Type != FrameBargeIn {
		t.Fatalf("expected barge-in on speech onset, got %s", barge.Type)
	}
	for i := 0; i < 4; i++ {
		if err := conn.Write(ctx, websocket.MessageBinary, silent); err != nil {
			t.Fatalf("write silence PCM: %v", err)
		}
	}

	asr := readEnvelope(t, conn)
	if asr.Type != FrameAsrResult {
		t.Fatalf("expected asr.result, got %s", asr.Type)
	}
	if payload, ok := asr.Data.(map[string]any); !ok || payload["text"] != "hello pcm" {
		t.Fatalf("unexpected asr payload: %v", asr.Data)
	}
	var deltas []string
	for {
		env := readEnvelope(t, conn)
		if env.Type == FrameLLMEnd {
			break
		}
		if env.Type == FrameLLMDelta {
			deltas = append(deltas, env.Data.(map[string]any)["text"].(string))
		}
	}
	if got := strings.Join(deltas, ""); got != "Hello, world" {
		t.Fatalf("expected 'Hello, world', got %q", got)
	}

	_, downlink, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read PCM downlink: %v", err)
	}
	wantDownlink := audio.ResampleLinear(ttsAudio, 24000, audio.OpusSampleRate)
	if !bytes.Equal(downlink, wantDownlink) {
		t.Fatalf("PCM downlink = %v, want %v", downlink, wantDownlink)
	}

	resampler := audio.NewStreamResampler(audio.OpusSampleRate, testVADConfig().SampleRate)
	wantUplink := append([]byte(nil), resampler.Feed(speech)...)
	for i := 0; i < 4; i++ {
		wantUplink = append(wantUplink, resampler.Feed(silent)...)
	}
	id := store.SessionID()
	if id == "" {
		t.Fatal("expected active session ID")
	}
	var stored []byte
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stored, err = os.ReadFile(store.AudioPath(id))
		if err == nil && bytes.Equal(stored, wantUplink) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !bytes.Equal(stored, wantUplink) {
		t.Fatalf("stored PCM = %d bytes, want %d bytes", len(stored), len(wantUplink))
	}
}

func TestTransportBargeInOnSpeechAudio(t *testing.T) {
	conn := newTestServer(t)
	_ = readEnvelope(t, conn) // hello

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// A 20ms speech Opus packet = speech onset.
	speech := encodeOpusFrame(t, testSpeechSamples())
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(llm, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, constraint, nil, testVADConfig(), 24000).Handle))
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(llm, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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

	// A silence Opus packet is persisted as its decoded 16kHz PCM.
	packet := encodeOpusFrame(t, make([]int16, audio.OpusFrameSamples))
	if err := conn.Write(ctx, websocket.MessageBinary, packet); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	expectedAudio := decodeOpusPacket(t, packet, testVADConfig().SampleRate)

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
		if err == nil && bytes.Equal(audio, expectedAudio) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !bytes.Equal(audio, expectedAudio) {
		t.Fatalf("expected persisted decoded PCM %v, got %v", expectedAudio, audio)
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, scorer, testVADConfig(), 24000).Handle))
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
	if env := readEnvelope(t, conn); env.Type != FrameSessionIdle {
		t.Fatalf("expected session.idle, got %s", env.Type)
	}
	env := readEnvelope(t, conn)
	if env.Type != FrameScoreResult {
		t.Fatalf("expected score.result, got %s", env.Type)
	}
	payload, ok := env.Data.(map[string]any)
	if !ok {
		t.Fatalf("expected score payload, got %v", env.Data)
	}
	if payload["session_id"] != id || payload["overall"].(float64) != 90 {
		t.Fatalf("unexpected score payload: %v", payload)
	}
	if payload["created_at"].(float64) <= 0 {
		t.Fatalf("expected created_at to be set, got %v", payload["created_at"])
	}
	dims, ok := payload["dimensions"].([]any)
	if !ok || len(dims) != 1 {
		t.Fatalf("unexpected dimensions payload: %v", payload["dimensions"])
	}
	first := dims[0].(map[string]any)
	if first["name"] != "depth" || first["score"].(float64) != 90 {
		t.Fatalf("unexpected dimension: %v", first)
	}

	score, err := store.Score(id)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if score.Overall != 90 || len(score.Dimensions) != 1 || score.Dimensions[0].Name != "depth" {
		t.Fatalf("unexpected stored score: %+v", score)
	}
}

type countingScoringLLM struct {
	calls atomic.Int32
}

func (c *countingScoringLLM) StreamChat(_ context.Context, _ string, _ []model.Message, onDelta func(string) error) error {
	n := c.calls.Add(1)
	return onDelta(fmt.Sprintf(`{"overall": %d, "dimensions": [{"name": "depth", "score": %d}]}`, 80+n, 80+n))
}

func TestTransportScoreRerun(t *testing.T) {
	store := newTestStore(t)
	llm := &countingScoringLLM{}
	scorer := analysis.NewScorer(llm, nil)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, scorer, testVADConfig(), 24000).Handle))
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

	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	if env := readEnvelope(t, conn); env.Type != FrameSessionIdle {
		t.Fatalf("expected session.idle, got %s", env.Type)
	}
	first := readEnvelope(t, conn)
	if first.Type != FrameScoreResult {
		t.Fatalf("expected first score.result, got %s", first.Type)
	}
	if overall := first.Data.(map[string]any)["overall"].(float64); overall != 81 {
		t.Fatalf("expected first score 81, got %v", overall)
	}

	sendEnvelope(t, conn, Envelope{Type: FrameScoreRerun})
	second := readEnvelope(t, conn)
	if second.Type != FrameScoreResult {
		t.Fatalf("expected rerun score.result, got %s", second.Type)
	}
	payload := second.Data.(map[string]any)
	if payload["session_id"] != id || payload["overall"].(float64) != 82 {
		t.Fatalf("unexpected rerun payload: %v", payload)
	}
	if llm.calls.Load() != 2 {
		t.Fatalf("expected 2 scoring calls, got %d", llm.calls.Load())
	}
	score, err := store.Score(id)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if score.Overall != 82 || len(score.Dimensions) != 1 || score.Dimensions[0].Score != 82 {
		t.Fatalf("expected latest-only stored score, got %+v", score)
	}
}

func TestTransportScoreRerunWithoutEndedSession(t *testing.T) {
	store := newTestStore(t)
	scorer := analysis.NewScorer(scoringLLM{}, nil)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, scorer, testVADConfig(), 24000).Handle))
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

	sendEnvelope(t, conn, Envelope{Type: FrameScoreRerun})
	env := readEnvelope(t, conn)
	if env.Type != FrameError {
		t.Fatalf("expected error frame, got %s", env.Type)
	}
	msg, _ := env.Data.(map[string]any)["message"].(string)
	if !strings.Contains(msg, "no ended session") {
		t.Fatalf("expected no-ended-session error, got %q", msg)
	}
}

type failingScoringLLM struct{}

func (failingScoringLLM) StreamChat(_ context.Context, _ string, _ []model.Message, onDelta func(string) error) error {
	return onDelta("not json")
}

func TestTransportScoringFailureEmitsError(t *testing.T) {
	store := newTestStore(t)
	scorer := analysis.NewScorer(failingScoringLLM{}, nil)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, fakeTTS{[]byte{0xAA, 0xBB}}, session.NewSession(0), store, interview.Constraint{}, scorer, testVADConfig(), 24000).Handle))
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
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	if env := readEnvelope(t, conn); env.Type != FrameSessionIdle {
		t.Fatalf("expected session.idle, got %s", env.Type)
	}
	env := readEnvelope(t, conn)
	if env.Type != FrameError {
		t.Fatalf("expected scoring error frame, got %s", env.Type)
	}
	msg, _ := env.Data.(map[string]any)["message"].(string)
	if !strings.Contains(msg, "scoring failed") {
		t.Fatalf("expected scoring failed message, got %q", msg)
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, tts, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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

	silent := make([]int16, audio.OpusFrameSamples)
	frames := encodeOpusFrames(t, [][]int16{testSpeechSamples(), silent, silent, silent, testSpeechSamples()})
	if err := conn.Write(ctx, websocket.MessageBinary, frames[0]); err != nil {
		t.Fatalf("write speech: %v", err)
	}
	if env := readEnvelope(t, conn); env.Type != FrameBargeIn {
		t.Fatalf("expected initial barge-in, got %s", env.Type)
	}
	for _, silence := range frames[1:4] {
		if err := conn.Write(ctx, websocket.MessageBinary, silence); err != nil {
			t.Fatalf("write silence: %v", err)
		}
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
	if err := conn.Write(ctx, websocket.MessageBinary, frames[4]); err != nil {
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

type gatedStreamingTTS struct {
	started chan struct{}
	proceed chan struct{}
}

func (g *gatedStreamingTTS) Synthesize(_ context.Context, _ string) ([]byte, error) {
	return nil, nil
}

func (g *gatedStreamingTTS) StreamSynthesize(ctx context.Context, _ string, onChunk func([]byte) error) error {
	const samples = 960 // 40ms at 24kHz; enough for the first 20ms Opus frame after resampler latency
	pcm := pcmTone(samples, 24000)
	if err := onChunk(pcm); err != nil {
		return err
	}
	close(g.started)
	select {
	case <-g.proceed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestTransportStreamsTTSBeforeCompletion(t *testing.T) {
	tts := &gatedStreamingTTS{started: make(chan struct{}), proceed: make(chan struct{})}
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, tts, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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

	// The first Opus packet must arrive while TTS is still blocked mid-stream.
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read streamed audio: %v", err)
	}
	pcm := decodeOpusPacket(t, data, audio.OpusSampleRate)
	if len(pcm) != audio.OpusFrameSamples*2 {
		t.Fatalf("expected one 20ms Opus frame, got %d bytes", len(pcm))
	}
	select {
	case <-tts.started:
	default:
		t.Fatalf("expected TTS stream to be in progress when packet arrived")
	}
	close(tts.proceed)
}

func TestTransportStreamsPCMTTSBeforeCompletion(t *testing.T) {
	tts := &gatedStreamingTTS{started: make(chan struct{}), proceed: make(chan struct{})}
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(fakeLLM{}, fakeASR{"hello voice"}, tts, session.NewSession(0), store, interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
	t.Cleanup(srv.Close)

	url := "ws" + srv.URL[len("http"):] + "/ws?audio=pcm"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	_ = readEnvelope(t, conn) // hello

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "hi"}})
	for {
		if env := readEnvelope(t, conn); env.Type == FrameLLMEnd {
			break
		}
	}

	// The first resampled PCM bytes must arrive while TTS is still blocked.
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read streamed PCM: %v", err)
	}
	want := audio.NewStreamResampler(24000, audio.OpusSampleRate).Feed(pcmTone(960, 24000))
	if !bytes.Equal(data, want) {
		t.Fatalf("streamed PCM = %d bytes, want %d bytes", len(data), len(want))
	}
	select {
	case <-tts.started:
	default:
		t.Fatalf("expected TTS stream to be in progress when PCM arrived")
	}
	close(tts.proceed)
}

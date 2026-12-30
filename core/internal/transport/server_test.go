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
	"slices"
	"strings"
	"sync"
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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

func TestTransportRepeatStartDuringReply(t *testing.T) {
	f := newControlFixture(t)
	t.Cleanup(f.closeStore)
	original, err := f.store.EnsurePracticeConfig(interview.Constraint{Persona: "original"})
	if err != nil {
		t.Fatal(err)
	}
	next, err := f.store.CreatePracticeConfig(storage.PracticeConfig{Name: "next", Persona: "other"})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := dialControl(t, f.server(t, nil))
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart, Data: map[string]string{"practice_config_id": original.ID}})
	id := sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
	// Do not wait for the asynchronous reply before the second start.
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "answer", TextOnly: true}})
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart, Data: map[string]string{"practice_config_id": next.ID}})
	expectEvent(t, conn, FrameChatAccepted)
	seen := map[FrameType]bool{}
	for range 3 {
		event := readEnvelope(t, conn)
		if seen[event.Type] || sessionIDOf(t, event) != id {
			t.Fatalf("duplicate or wrong session: %+v", event)
		}
		seen[event.Type] = true
		switch event.Type {
		case FrameLLMDelta, FrameLLMEnd:
		case FrameSessionStatus:
			practice := event.Data.(map[string]any)["practice_config"].(map[string]any)
			if !controlOf(t, event) || practice["id"] != original.ID {
				t.Fatalf("repeat start replaced the active practice: %+v", event)
			}
		default:
			t.Fatalf("unexpected event: %+v", event)
		}
	}
	// A stale next-session selection must not prevent recovery of this session.
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart, Data: map[string]string{"practice_config_id": "missing"}})
	if repeat := expectEvent(t, conn, FrameSessionStatus); !controlOf(t, repeat) || sessionIDOf(t, repeat) != id {
		t.Fatalf("repeat start lost control: %+v", repeat)
	}
}

func TestTransportUsesSessionPracticeSnapshotAfterEditAndSwitch(t *testing.T) {
	store := newTestStore(t)
	first, err := store.EnsurePracticeConfig(interview.Constraint{
		Persona:      "first interviewer",
		Rubric:       []interview.RubricDimension{{Name: "depth", Criteria: "original criteria"}},
		QuestionBank: []string{"first question"},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreatePracticeConfig(storage.PracticeConfig{
		Name: "second", Persona: "second interviewer", QuestionBank: []string{"second question"},
	})
	if err != nil {
		t.Fatal(err)
	}
	llm := &recordingLLM{}
	// The scoring client differs from the chat client and has no default
	// dimensions. Only the first practice can accept its "depth" score.
	scorer := analysis.NewScorer(scoringLLM{}, nil)
	server := NewServer(&model.Providers{LLM: llm}, NewConversation(session.NewSession(0), store), interview.Constraint{}, scorer, testVADConfig(), 24000)
	srv := httptest.NewServer(http.HandlerFunc(server.Handle))
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _ := dialControl(t, url)
	start := func(practice storage.PracticeConfig) string {
		t.Helper()
		sendEnvelope(t, conn, Envelope{Type: FrameSessionStart, Data: map[string]string{"practice_config_id": practice.ID}})
		return sessionIDOf(t, expectEvent(t, conn, FrameSessionStatus))
	}
	answer := func(text string, practice storage.PracticeConfig) {
		t.Helper()
		sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: text, TextOnly: true}})
		expectEvent(t, conn, FrameChatAccepted)
		expectEvent(t, conn, FrameLLMDelta)
		expectEvent(t, conn, FrameLLMEnd)
		if system, _ := llm.last(); system != practice.Constraint().SystemPrompt() {
			t.Fatalf("wrong opening prompt for %s: %q", practice.ID, system)
		}
	}
	for _, bad := range []any{"missing", "", 123} {
		sendEnvelope(t, conn, Envelope{Type: FrameSessionStart, Data: map[string]any{"practice_config_id": bad}})
		expectEvent(t, conn, FrameError)
		if store.SessionID() != "" {
			t.Fatal("invalid selection started a default session")
		}
	}
	id := start(first)
	answer("A1", first)
	if _, err := store.UpdatePracticeConfig(first.ID, storage.PracticeConfig{Name: "edited", Persona: "edited interviewer"}); err != nil {
		t.Fatal(err)
	}
	conn.CloseNow()
	conn, snap := dialControl(t, url)
	if !snap.Control || snap.SessionID != id || snap.PracticeConfig == nil || snap.PracticeConfig.Persona != first.Persona {
		t.Fatalf("lost opening conditions after reconnect: %+v", snap)
	}
	answer("A2", first)
	sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
	expectEvent(t, conn, FrameSessionIdle)
	expectEvent(t, conn, FrameScoreResult)
	if next := start(second); next == id {
		t.Fatal("new practice reused session")
	}
	answer("B1", second)
	sendEnvelope(t, conn, Envelope{Type: FrameScoreRerun, Data: map[string]any{"session_id": id, "score_attempt": 1}})
	expectEvent(t, conn, FrameScoreStatus)
	if got := sessionIDOf(t, expectEvent(t, conn, FrameScoreResult)); got != id {
		t.Fatalf("rerun targeted %s instead of %s", got, id)
	}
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	startTestSession(t, conn)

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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello pcm"}, TTS: fakeTTS{ttsAudio}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	startTestSession(t, conn)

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
	startTestSession(t, conn)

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
	mu           sync.Mutex
	lastSystem   string
	lastMessages []model.Message
}

func (r *recordingLLM) StreamChat(_ context.Context, system string, messages []model.Message, onDelta func(string) error) error {
	r.mu.Lock()
	r.lastSystem = system
	r.lastMessages = messages
	r.mu.Unlock()
	return onDelta("ok")
}

func (r *recordingLLM) last() (string, []model.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastSystem, r.lastMessages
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: llm, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), constraint, nil, testVADConfig(), 24000).Handle))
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
	startTestSession(t, conn)

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "hi"}})
	for {
		if env := readEnvelope(t, conn); env.Type == FrameLLMEnd {
			break
		}
	}

	system, _ := llm.last()
	if !strings.Contains(system, "rigorous technical interviewer") {
		t.Fatalf("expected persona in system prompt, got:\n%s", system)
	}
	if !strings.Contains(system, "depth") {
		t.Fatalf("expected rubric in system prompt, got:\n%s", system)
	}
	if !strings.Contains(system, "Explain your hardest project.") {
		t.Fatalf("expected question bank in system prompt, got:\n%s", system)
	}
}

func TestTransportChatUsesSessionContext(t *testing.T) {
	llm := &recordingLLM{}
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: llm, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	startTestSession(t, conn)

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
	if _, messages := llm.last(); !slices.Equal(messages, want) {
		t.Fatalf("expected second turn context %+v, got %+v", want, messages)
	}
}

func TestTransportPersistsChatAndAudio(t *testing.T) {
	store := newTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	scorer := analysis.NewScorer(scoringLLM{}, []interview.RubricDimension{{Name: "depth"}})
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, scorer, testVADConfig(), 24000).Handle))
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
	scorer := analysis.NewScorer(llm, []interview.RubricDimension{{Name: "depth"}})
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, scorer, testVADConfig(), 24000).Handle))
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

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "valid answer", TextOnly: true}})
	expectEvent(t, conn, FrameChatAccepted)
	for readEnvelope(t, conn).Type != FrameLLMEnd {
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
		t.Fatalf("expected latest stored score, got %+v", score)
	}
	_, reports, err := store.SessionReports(id)
	if err != nil || len(reports) != 2 || reports[0].Overall != 82 || reports[1].Overall != 81 || len(reports[1].Dimensions) != 1 || reports[1].Dimensions[0].Score != 81 {
		t.Fatal("earlier report was replaced")
	}
}

func TestTransportScoreRerunWithoutEndedSession(t *testing.T) {
	store := newTestStore(t)
	scorer := analysis.NewScorer(scoringLLM{}, []interview.RubricDimension{{Name: "depth"}})
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, scorer, testVADConfig(), 24000).Handle))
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: fakeTTS{[]byte{0xAA, 0xBB}}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, scorer, testVADConfig(), 24000).Handle))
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
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "valid answer", TextOnly: true}})
	expectEvent(t, conn, FrameChatAccepted)
	for readEnvelope(t, conn).Type != FrameLLMEnd {
	}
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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: tts}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	startTestSession(t, conn)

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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: tts}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	startTestSession(t, conn)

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
	srv := httptest.NewServer(http.HandlerFunc(NewServer(&model.Providers{LLM: fakeLLM{}, ASR: fakeASR{"hello voice"}, TTS: tts}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000).Handle))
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
	startTestSession(t, conn)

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

func startTestSession(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	if got := readEnvelope(t, conn); got.Type != FrameSessionStatus {
		t.Fatalf("expected active session, got %+v", got)
	}
}

// A slow provider can finish work even after its client has cancelled the
// request. Keep the release signal separate from cancellation.
type heldASR struct {
	requests chan chan string
	returned chan error
}

func newHeldASR() *heldASR {
	return &heldASR{make(chan chan string, 4), make(chan error, 4)}
}

func (a *heldASR) Transcribe(ctx context.Context, _ []byte) (string, error) {
	release := make(chan string, 1)
	a.requests <- release
	text := <-release
	a.returned <- ctx.Err()
	return text, nil
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for provider")
		var zero T
		return zero
	}
}

func voiceServer(t *testing.T, mode string, asr model.ASR, llm model.LLM, tts model.TTS, scorer *analysis.Scorer) string {
	t.Helper()
	return voiceServerWithTimeout(t, mode, asr, llm, tts, scorer, 0)
}

func voiceServerWithTimeout(t *testing.T, mode string, asr model.ASR, llm model.LLM, tts model.TTS, scorer *analysis.Scorer, timeout time.Duration) string {
	t.Helper()
	server := NewServer(&model.Providers{LLM: llm, ASR: asr, TTS: tts}, NewConversation(session.NewSession(0), newTestStore(t)), interview.Constraint{}, scorer, testVADConfig(), 24000)
	if timeout > 0 {
		server.FinalizationTimeout = timeout
	}
	srv := httptest.NewServer(http.HandlerFunc(server.Handle))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?audio=" + mode
}

func connectVoice(t *testing.T, url string) (*websocket.Conn, SessionSnapshotData) {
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

// Unlike readEnvelope, this must also catch stray downlink audio.
func expectEvent(t *testing.T, conn *websocket.Conn, want FrameType) Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("waiting for %s: %v", want, err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("unexpected audio before %s", want)
	}
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil || env.Type != want {
		t.Fatalf("expected %s, got %s", want, data)
	}
	return env
}

func sendVoice(t *testing.T, conn *websocket.Conn, mode string, speech, silence int) {
	t.Helper()
	writeVoiceFrames(t, conn, mode, speech, silence)
	if speech > 0 {
		expectEvent(t, conn, FrameBargeIn)
	}
}
func writeVoiceFrames(t *testing.T, conn *websocket.Conn, mode string, speech, silence int) {
	t.Helper()
	var frames [][]int16
	for range speech {
		frames = append(frames, testSpeechSamples())
	}
	for range silence {
		frames = append(frames, make([]int16, audio.OpusFrameSamples))
	}
	var packets [][]byte
	if mode == "opus" {
		packets = encodeOpusFrames(t, frames)
	} else {
		for _, frame := range frames {
			packets = append(packets, pcmBytes(frame))
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, frame := range packets {
		if err := conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTransportLateASRDoesNotEnterNextSession(t *testing.T) {
	for _, mode := range []string{"opus", "pcm"} {
		t.Run(mode, func(t *testing.T) {
			asr := newHeldASR()
			scoring := captureLLM{make(chan []model.Message, 2), `{"overall":91,"dimensions":[]}`}
			url := voiceServerWithTimeout(t, mode, asr, fakeLLM{}, fakeTTS{pcmTone(480, 24000)}, analysis.NewScorer(scoring, nil), 350*time.Millisecond)
			conn, _ := connectVoice(t, url)
			startTestSession(t, conn)
			sendVoice(t, conn, mode, 10, 5)
			release := receive(t, asr.requests)
			sendVoice(t, conn, mode, 10, 5)
			second := receive(t, asr.requests)
			sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "supplement"}})
			sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
			waiting := expectEvent(t, conn, FrameSessionStatus)
			id := sessionIDOf(t, waiting)
			progress := waiting.Data.(map[string]any)["finalization"].(map[string]any)
			deadline := progress["deadline_at"]
			if deadline == nil || progress["pending"] != float64(2) {
				t.Fatalf("progress: %+v", progress)
			}
			second <- "second"
			if err := receive(t, asr.returned); err != nil {
				t.Fatal(err)
			}
			updated := expectEvent(t, conn, FrameSessionStatus).Data.(map[string]any)["finalization"].(map[string]any)
			if updated["pending"] != float64(1) {
				t.Fatalf("waiting for one utterance: %+v", updated)
			}
			conn.CloseNow()
			conn, _ = connectVoice(t, url)
			for _, kind := range []FrameType{FrameSessionEnd, FrameSessionStart} {
				sendEnvelope(t, conn, Envelope{Type: kind})
				ev := expectEvent(t, conn, FrameSessionStatus)
				info := ev.Data.(map[string]any)["finalization"].(map[string]any)
				if sessionIDOf(t, ev) != id || info["deadline_at"] != deadline || info["pending"] != float64(1) {
					t.Fatalf("deadline or progress changed: %+v", ev)
				}
			}
			sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "blocked"}})
			expectReadOnlyError(t, conn)
			sendVoice(t, conn, mode, 0, 1)
			expectReadOnlyError(t, conn)
			if len(scoring.histories) != 0 {
				t.Fatal("premature score")
			}
			idle := expectEvent(t, conn, FrameSessionIdle)
			info := idle.Data.(map[string]any)["finalization"].(map[string]any)
			missing := info["missing"].([]any)
			if len(missing) != 1 || missing[0].(map[string]any)["position"] != float64(1) || missing[0].(map[string]any)["reason"] != "timeout" {
				t.Fatalf("wrong missing range: %+v", idle)
			}
			expectEvent(t, conn, FrameScoreResult)
			if got := receive(t, scoring.histories); !slices.Equal(got, []model.Message{{Role: "user", Content: "second"}, {Role: "user", Content: "supplement"}}) {
				t.Fatalf("score input after timeout: %+v", got)
			}
			probe, a := connectVoice(t, url)
			probe.CloseNow()

			sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
			expectEvent(t, conn, FrameSessionStatus)
			release <- "only in A"
			if err := receive(t, asr.returned); err != context.Canceled {
				t.Fatalf("ended session still accepts ASR work: %v", err)
			}
			_, b := connectVoice(t, url)
			if !slices.Equal(a.Messages, []SnapshotMessage{{"user", "second"}, {"user", "supplement"}}) || a.Status != StatusIdle || b.Status != StatusActive || a.SessionID == "" || b.SessionID == "" || a.SessionID == b.SessionID || len(b.Messages) != 0 {
				t.Fatalf("history A=%d B=%d, snapshots A=%+v B=%+v", len(a.Messages), len(b.Messages), a, b)
			}
			sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
			expectEvent(t, conn, FrameSessionIdle)
			_, ended := connectVoice(t, url)
			if ended.SessionID != b.SessionID || len(ended.Messages) != 0 {
				t.Fatalf("expected empty B after reconnect, got %+v", ended)
			}
		})
	}
}

type observedASR struct {
	requests chan int
}

func (a observedASR) Transcribe(_ context.Context, wav []byte) (string, error) {
	a.requests <- len(wav)
	return "unexpected transcription", nil
}

func TestTransportSpeechDoesNotCrossEndpointBoundary(t *testing.T) {
	for _, mode := range []string{"opus", "pcm"} {
		t.Run(mode, func(t *testing.T) {
			asr := newHeldASR()
			scoring := captureLLM{make(chan []model.Message, 2), `{"overall":87,"dimensions":[]}`}
			url := voiceServer(t, mode, asr, fakeLLM{}, fakeTTS{}, analysis.NewScorer(scoring, nil))
			conn, _ := connectVoice(t, url)
			startTestSession(t, conn)
			sendVoice(t, conn, mode, 10, 0)
			sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
			status := expectEvent(t, conn, FrameSessionStatus)
			if status.Data.(map[string]any)["status"] != "finalizing" || controlOf(t, status) {
				t.Fatalf("expected finalizing without input control: %+v", status)
			}
			release := receive(t, asr.requests)
			sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
			if ev := expectEvent(t, conn, FrameSessionStatus); ev.Data.(map[string]any)["status"] != "finalizing" || sessionIDOf(t, ev) != sessionIDOf(t, status) {
				t.Fatalf("start during finalization: %+v", ev)
			}
			if len(scoring.histories) != 0 {
				t.Fatal("scored before last utterance")
			}
			release <- "last words"
			if idle := expectEvent(t, conn, FrameSessionIdle); sessionIDOf(t, idle) != sessionIDOf(t, status) {
				t.Fatal("ended wrong session")
			}
			expectEvent(t, conn, FrameScoreResult)
			if got := receive(t, scoring.histories); !slices.Equal(got, []model.Message{{Role: "user", Content: "last words"}}) {
				t.Fatalf("final score input = %+v", got)
			}
			probe, a := connectVoice(t, url)
			probe.CloseNow()
			if !slices.Equal(a.Messages, []SnapshotMessage{{"user", "last words"}}) {
				t.Fatalf("A's transcript = %+v", a)
			}
			startTestSession(t, conn)
			sendVoice(t, conn, mode, 0, 10)
			sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
			if idle := expectEvent(t, conn, FrameSessionIdle); idle.Data.(map[string]any)["scoring"] != false {
				t.Fatalf("scored silent B: %+v", idle)
			}
			_, b := connectVoice(t, url)
			if len(b.Messages) != 0 {
				t.Fatalf("silence alone produced messages: %+v", b.Messages)
			}
			select {
			case <-asr.requests:
				t.Fatal("B submitted A's speech again")
			default:
			}
		})
	}
}

type captureLLM struct {
	histories chan []model.Message
	reply     string
}

func (l captureLLM) StreamChat(_ context.Context, _ string, messages []model.Message, onDelta func(string) error) error {
	l.histories <- messages
	return onDelta(l.reply)
}

func TestTransportKeepsSpeechInOrderWhenASRFinishesInReverse(t *testing.T) {
	for _, mode := range []string{"opus", "pcm"} {
		t.Run(mode, func(t *testing.T) {
			asr := newHeldASR()
			llm := captureLLM{make(chan []model.Message, 4), "one follow-up"}
			scoring := captureLLM{make(chan []model.Message, 1), `{"overall":87,"dimensions":[]}`}
			url := voiceServer(t, mode, asr, llm, fakeTTS{}, analysis.NewScorer(scoring, nil))
			conn, _ := connectVoice(t, url)
			sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
			expectEvent(t, conn, FrameSessionStatus)
			sendVoice(t, conn, mode, 4, 5)
			first := receive(t, asr.requests)
			sendVoice(t, conn, mode, 4, 5)
			second := receive(t, asr.requests)
			second <- "second"
			if err := receive(t, asr.returned); err != nil {
				t.Fatal(err)
			}
			first <- "first"
			if err := receive(t, asr.returned); err != nil {
				t.Fatalf("speaking again cancelled the previous transcription: %v", err)
			}
			for _, text := range []string{"first", "second"} {
				event := expectEvent(t, conn, FrameAsrResult)
				if event.Data.(map[string]any)["text"] != text {
					t.Fatalf("want transcript %q, got %+v", text, event)
				}
			}
			expectEvent(t, conn, FrameLLMDelta)
			expectEvent(t, conn, FrameLLMEnd)
			history := []model.Message{{Role: "user", Content: "first"}, {Role: "user", Content: "second"}}
			if got := receive(t, llm.histories); !slices.Equal(got, history) {
				t.Fatalf("follow-up used %+v, want %+v", got, history)
			}
			sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
			expectEvent(t, conn, FrameSessionIdle)
			expectEvent(t, conn, FrameScoreResult)
			history = append(history, model.Message{Role: "assistant", Content: "one follow-up"})
			if got := receive(t, scoring.histories); !slices.Equal(got, history) {
				t.Fatalf("scoring used %+v, want %+v", got, history)
			}
			_, snapshot := connectVoice(t, url)
			want := []SnapshotMessage{{"user", "first"}, {"user", "second"}, {"assistant", "one follow-up"}}
			if !slices.Equal(snapshot.Messages, want) {
				t.Fatalf("restored %+v, want %+v", snapshot.Messages, want)
			}
		})
	}
}

// delayedReply deliberately delivers a late callback despite cancellation.
type delayedReply struct {
	stage            string
	started, release chan struct{}
	callback         chan error
	history          chan []model.Message
}

func (d *delayedReply) StreamChat(_ context.Context, _ string, messages []model.Message, delta func(string) error) error {
	d.history <- messages
	if messages[len(messages)-1].Content == "A" {
		if d.stage == "generation" {
			close(d.started)
			<-d.release
			d.callback <- delta("late A")
			return nil
		}
		return delta("answer A")
	}
	return delta("answer B")
}

func (d *delayedReply) Synthesize(context.Context, string) ([]byte, error) {
	return nil, fmt.Errorf("expected streaming synthesis")
}

func (d *delayedReply) StreamSynthesize(_ context.Context, text string, chunk func([]byte) error) error {
	if text == "answer A" && d.stage == "synthesis" {
		close(d.started)
		<-d.release
		d.callback <- chunk(pcmTone(960, 24000))
	}
	return nil
}

func TestTransportDelayedRepliesStayInSession(t *testing.T) {
	for _, mode := range []string{"opus", "pcm"} {
		for _, stage := range []string{"generation", "synthesis"} {
			t.Run(mode+"/"+stage, func(t *testing.T) {
				d := &delayedReply{stage, make(chan struct{}), make(chan struct{}), make(chan error, 1), make(chan []model.Message, 4)}
				scoring := captureLLM{make(chan []model.Message, 2), `{"overall":87,"dimensions":[]}`}
				url := voiceServer(t, mode, fakeASR{"A"}, d, d, analysis.NewScorer(scoring, nil))
				conn, _ := connectVoice(t, url)
				start := func() string {
					sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
					return expectEvent(t, conn, FrameSessionStatus).Data.(map[string]any)["session_id"].(string)
				}
				end := func(id string, want []model.Message) {
					t.Helper()
					sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
					for _, kind := range []FrameType{FrameSessionIdle, FrameScoreResult} {
						event := expectEvent(t, conn, kind)
						if event.Data.(map[string]any)["session_id"] != id {
							t.Fatalf("wrong session: %+v", event)
						}
					}
					if got := receive(t, scoring.histories); !slices.Equal(got, want) {
						t.Fatalf("score received %+v, want %+v", got, want)
					}
				}
				a := start()
				sendVoice(t, conn, mode, 4, 5)
				transcript := expectEvent(t, conn, FrameAsrResult)
				history := []model.Message{{Role: "user", Content: "A"}}
				if stage == "synthesis" {
					expectEvent(t, conn, FrameLLMDelta)
					expectEvent(t, conn, FrameLLMEnd)
					history = append(history, model.Message{Role: "assistant", Content: "answer A"})
				}
				receive(t, d.started)
				receive(t, d.history)
				end(a, history)
				b := start()
				close(d.release)
				if err := receive(t, d.callback); err == nil {
					t.Fatal("late callback accepted")
				}
				if transcript.Data.(map[string]any)["session_id"] != a {
					t.Errorf("unattributed transcript: %+v", transcript)
				}
				sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "B"}})
				if got := receive(t, d.history); !slices.Equal(got, []model.Message{{Role: "user", Content: "B"}}) {
					t.Fatalf("B model input: %+v", got)
				}
				expectEvent(t, conn, FrameChatAccepted)
				delta := expectEvent(t, conn, FrameLLMDelta)
				data := delta.Data.(map[string]any)
				if data["session_id"] != b || data["text"] != "answer B" {
					t.Errorf("unexpected B reply: %+v", delta)
				}
				expectEvent(t, conn, FrameLLMEnd)
				end(b, []model.Message{{Role: "user", Content: "B"}, {Role: "assistant", Content: "answer B"}})
				_, snapshot := connectVoice(t, url)
				if a == b || snapshot.SessionID != b || !slices.Equal(snapshot.Messages, []SnapshotMessage{{"user", "B"}, {"assistant", "answer B"}}) {
					t.Fatalf("B after reconnect: %+v", snapshot)
				}
			})
		}
	}
}

func TestTransportTextFollowsPendingSpeech(t *testing.T) {
	asr := newHeldASR()
	llm := captureLLM{make(chan []model.Message, 2), "follow-up"}
	url := voiceServer(t, "pcm", asr, llm, fakeTTS{}, nil)
	conn, _ := connectVoice(t, url)
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	status := expectEvent(t, conn, FrameSessionStatus)
	sendVoice(t, conn, "pcm", 4, 5)
	first := receive(t, asr.requests)
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "supplement"}})
	// A repeated start is a read-loop barrier while the ASR service is held.
	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	expectEvent(t, conn, FrameSessionStatus)
	first <- "spoken"
	expectEvent(t, conn, FrameAsrResult)
	ack := expectEvent(t, conn, FrameChatAccepted).Data.(map[string]any)
	if ack["text"] != "supplement" || ack["session_id"] != status.Data.(map[string]any)["session_id"] {
		t.Fatalf("unexpected text acknowledgement: %+v", ack)
	}
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
	want := []model.Message{{Role: "user", Content: "spoken"}, {Role: "user", Content: "supplement"}}
	if got := receive(t, llm.histories); !slices.Equal(got, want) {
		t.Fatalf("mixed input order: %+v", got)
	}
}

func TestTransportIdleInputCannotStartATurn(t *testing.T) {
	llm := captureLLM{make(chan []model.Message, 4), "follow-up"}
	store := newTestStore(t)
	server := NewServer(&model.Providers{LLM: llm, ASR: fakeASR{"spoken"}, TTS: fakeTTS{}}, NewConversation(session.NewSession(0), store), interview.Constraint{}, nil, testVADConfig(), 24000)
	srv := httptest.NewServer(http.HandlerFunc(server.Handle))
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?audio=pcm"
	conn, snapshot := connectVoice(t, url)
	if snapshot.Status != StatusIdle || snapshot.Control {
		t.Fatalf("expected idle read-only snapshot, got %+v", snapshot)
	}

	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "idle"}})
	if env := expectEvent(t, conn, FrameError); env.Data.(map[string]any)["kind"] != "readonly" {
		t.Fatalf("expected readonly error for idle text, got %+v", env)
	}
	if err := conn.Write(t.Context(), websocket.MessageBinary, pcmBytes(testSpeechSamples())); err != nil {
		t.Fatal(err)
	}
	if env := expectEvent(t, conn, FrameError); env.Data.(map[string]any)["kind"] != "readonly" {
		t.Fatalf("expected readonly error for idle speech, got %+v", env)
	}
	select {
	case got := <-llm.histories:
		t.Fatalf("idle text reached model: %+v", got)
	default:
	}

	sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
	status := expectEvent(t, conn, FrameSessionStatus)
	if status.Data.(map[string]any)["control"] != true {
		t.Fatalf("expected control after start, got %+v", status)
	}
	id := status.Data.(map[string]any)["session_id"].(string)
	if store.SessionID() != id {
		t.Fatalf("expected active session %s, got %s", id, store.SessionID())
	}

	// Voice, barge-in and text assertions are preserved once a session exists.
	sendVoice(t, conn, "pcm", 4, 5)
	if event := expectEvent(t, conn, FrameAsrResult); event.Data.(map[string]any)["text"] != "spoken" {
		t.Fatalf("unexpected transcript: %+v", event)
	}
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
	sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "actual"}})
	expectEvent(t, conn, FrameChatAccepted)
	expectEvent(t, conn, FrameLLMDelta)
	expectEvent(t, conn, FrameLLMEnd)
	want := []model.Message{{Role: "user", Content: "spoken"}, {Role: "assistant", Content: "follow-up"}, {Role: "user", Content: "actual"}}
	var last []model.Message
	for range 2 {
		last = receive(t, llm.histories)
	}
	if !slices.Equal(last, want) {
		t.Fatalf("idle input reached model: %+v, want %+v", last, want)
	}
	msgs, err := store.Messages(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || msgs[0].Content != "spoken" || msgs[1].Content != "follow-up" || msgs[2].Content != "actual" || msgs[3].Content != "follow-up" {
		t.Fatalf("unexpected persisted messages after idle input: %+v", msgs)
	}
}

type concurrentScoring struct {
	started chan []model.Message
	release chan struct{}
}

func (s concurrentScoring) StreamChat(ctx context.Context, _ string, messages []model.Message, delta func(string) error) error {
	s.started <- messages
	select {
	case <-s.release:
		if len(messages) > 0 && messages[0].Content == "A" {
			return delta(`{"overall":83,"dimensions":[]}`)
		}
		return delta(`{"overall":92,"dimensions":[]}`)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestTransportOverlappingScoresKeepTheirSessions(t *testing.T) {
	scoring := concurrentScoring{make(chan []model.Message, 2), make(chan struct{})}
	llm := captureLLM{make(chan []model.Message, 2), "follow-up"}
	url := voiceServer(t, "pcm", fakeASR{}, llm, fakeTTS{}, analysis.NewScorer(scoring, nil))
	conn, _ := connectVoice(t, url)
	want := map[string]float64{}
	for _, turn := range []struct {
		text  string
		score float64
	}{{"A", 83}, {"B", 92}} {
		sendEnvelope(t, conn, Envelope{Type: FrameSessionStart})
		status := expectEvent(t, conn, FrameSessionStatus)
		want[status.Data.(map[string]any)["session_id"].(string)] = turn.score
		sendEnvelope(t, conn, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: turn.text}})
		expectEvent(t, conn, FrameChatAccepted)
		expectEvent(t, conn, FrameLLMDelta)
		expectEvent(t, conn, FrameLLMEnd)
		sendEnvelope(t, conn, Envelope{Type: FrameSessionEnd})
		expectEvent(t, conn, FrameSessionIdle)
		history := receive(t, scoring.started)
		if len(history) != 2 || history[0].Content != turn.text {
			t.Fatalf("unexpected scoring transcript: %+v", history)
		}
	}
	close(scoring.release)
	for range 2 {
		score := expectEvent(t, conn, FrameScoreResult).Data.(map[string]any)
		id := score["session_id"].(string)
		if score["overall"] != want[id] {
			t.Fatalf("wrong score %+v, remaining %+v", score, want)
		}
		delete(want, id)
	}
}

// A disconnect during an unfinished utterance must not let the next
// connection overtake an earlier transcription still in flight.
func TestTransportDisconnectedUtteranceKeepsEarlierSpeechInOrder(t *testing.T) {
	asr := newHeldASR()
	llm := captureLLM{make(chan []model.Message, 2), "follow-up"}
	url := voiceServer(t, "pcm", asr, llm, fakeTTS{}, nil)
	first, _ := connectVoice(t, url)
	startTestSession(t, first)
	sendVoice(t, first, "pcm", 4, 5)
	release := receive(t, asr.requests)
	sendVoice(t, first, "pcm", 4, 0)
	first.Close(websocket.StatusNormalClosure, "")
	next, _ := connectVoice(t, url)
	sendEnvelope(t, next, Envelope{Type: FrameChatSend, Data: ChatSendData{Text: "next"}})
	sendEnvelope(t, next, Envelope{Type: FrameSessionStart})
	expectEvent(t, next, FrameSessionStatus)
	release <- "first"
	expectEvent(t, next, FrameChatAccepted)
	expectEvent(t, next, FrameLLMDelta)
	expectEvent(t, next, FrameLLMEnd)
	want := []model.Message{{Role: "user", Content: "first"}, {Role: "user", Content: "next"}}
	if got := receive(t, llm.histories); !slices.Equal(got, want) {
		t.Fatalf("context after reconnect: %+v, want %+v", got, want)
	}
}

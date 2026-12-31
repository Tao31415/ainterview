package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

// Exercise the same HTTP endpoints and WebSocket as the browser. No model
// requests should leave the test server, even on an empty first launch.
func serveCore(t *testing.T, path string) string {
	return serveCoreInDir(t, path, t.TempDir())
}

func serveCoreInDir(t *testing.T, path, dir string) string {
	t.Helper()
	base, _ := startCoreInDir(t, path, dir)
	return base
}

func startCoreInDir(t *testing.T, path, dir string) (string, func()) {
	t.Helper()
	for _, kind := range []string{"LLM", "ASR", "TTS", "OPENAI"} {
		for _, key := range []string{"API_KEY", "BASE_URL", "MODEL"} {
			t.Setenv(kind+"_"+key, "")
		}
	}
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = config.Default()
	} else if err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}

	app := &coreApp{conversation: transport.NewConversation(session.NewSession(0), store), configPath: path}
	if err := app.rebuild(cfg); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.routes(store))
	stop := sync.OnceFunc(func() { srv.Close(); store.Close() })
	t.Cleanup(stop)
	return srv.URL, stop
}

func request(t *testing.T, method, url string, body any, status int) []byte {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != status {
		t.Fatalf("%s %s status %d, want %d", method, url, res.StatusCode, status)
	}
	if bytes.Contains(out, []byte("private-marker")) {
		t.Fatal("response exposed a credential")
	}
	return out
}

func TestFirstRunEditableLists(t *testing.T) {
	for name, yaml := range map[string]string{
		"no file": "", "no lists": "interview: {}", "null": "interview: {rubric: null, question_bank: null}",
		"missing rubric": "interview: {question_bank: [intro]}", "missing questions": "interview: {rubric: [{name: depth}]}",
		"empty": "interview: {rubric: [], question_bank: []}",
	} {
		t.Run(name, func(t *testing.T) {
			path := t.TempDir() + "/new/config.yaml"
			if yaml != "" {
				if err := os.MkdirAll(strings.TrimSuffix(path, "/config.yaml"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
					t.Fatal(err)
				}
			}
			url := serveCore(t, path) + "/config"
			var cfg config.Config
			if err := json.Unmarshal(request(t, "GET", url, nil, 200), &cfg); err != nil {
				t.Fatal(err)
			}
			if cfg.Interview.Rubric == nil || cfg.Interview.QuestionBank == nil {
				t.Fatal("expected two editable arrays")
			}
			if (len(cfg.Interview.Rubric) > 0) != (name == "missing questions") || (len(cfg.Interview.QuestionBank) > 0) != (name == "missing rubric") {
				t.Fatal("existing list lost")
			}
			cfg.Interview.QuestionBank = []string{"intro"}
			cfg.Interview.Rubric = nil
			for _, data := range [][]byte{request(t, "PUT", url, cfg, 200), request(t, "GET", serveCore(t, path)+"/config", nil, 200)} {
				var got configView
				if err := json.Unmarshal(data, &got); err != nil || got.Interview.Rubric == nil || len(got.Interview.QuestionBank) != 1 {
					t.Fatal("list round trip failed")
				}
			}
		})
	}
}

type checkEvent struct {
	Type string `json:"type"`
	Data struct {
		Opening     *storage.Opening  `json:"opening"`
		Retake      *testRetakeSource `json:"retake"`
		Kind        string            `json:"kind"`
		OK          bool              `json:"ok"`
		Message     string            `json:"message"`
		Text        string            `json:"text"`
		ID          string            `json:"session_id"`
		ReplyID     uint32            `json:"reply_id"`
		Status      string            `json:"status"`
		ScoreStatus string            `json:"score_status"`
		Attempt     int               `json:"score_attempt"`
	} `json:"data"`
}

func connectCore(t *testing.T, base string, expectedIdleID ...string) (func(string, any), func(string) checkEvent, func()) {
	t.Helper()
	return connectCoreSocket(t, base+"/ws", expectedIdleID...)
}

func connectCoreSocket(t *testing.T, endpoint string, expectedIdleID ...string) (func(string, any), func(string) checkEvent, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(endpoint, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	send := func(kind string, data any) {
		t.Helper()
		if err := wsjson.Write(ctx, c, map[string]any{"type": kind, "data": data}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(want string) checkEvent {
		t.Helper()
		var ev checkEvent
		typ, data, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("private-marker")) {
			t.Fatal("WebSocket exposed a credential")
		}
		if typ != websocket.MessageText || json.Unmarshal(data, &ev) != nil || ev.Type != want {
			t.Fatalf("got %q, want %s", ev.Type, want)
		}
		return ev
	}
	read("hello")
	wantID := ""
	if len(expectedIdleID) > 0 {
		wantID = expectedIdleID[0]
	}
	if data := read("session.snapshot").Data; data.Status != "idle" || data.ID != wantID {
		t.Fatalf("expected idle snapshot for %q, got %+v", wantID, data)
	}
	return send, read, func() { c.CloseNow() }
}

func TestProviderChecksAndTextPractice(t *testing.T) {
	var fail atomic.Bool
	var synthesis atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/speech" {
			synthesis.Add(1)
		}
		if fail.Load() {
			http.Error(w, "private-marker", 401)
			return
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			reply := "follow-up"
			if bytes.Contains(body, []byte("evaluator")) {
				reply = `{"overall":91,"dimensions":[]}`
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", reply)
		case "/v1/audio/transcriptions":
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error("missing sample")
				w.WriteHeader(400)
				return
			}
			defer f.Close()
			wav, _ := io.ReadAll(f)
			if len(wav) <= 44 || string(wav[:4]) != "RIFF" || !bytes.Equal(wav[44:], make([]byte, len(wav)-44)) {
				t.Error("expected synthetic silence")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"text":""}`)
		case "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/pcm")
			w.Write([]byte{1, 2, 3, 4})
		default:
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	path := t.TempDir() + "/config.yaml"
	base := serveCore(t, path)
	cfg := config.Config{}
	cfg.LLM.Model = "local"
	cfg.LLM.BaseURL = mock.URL + "/v1"
	cfg.ASR.BaseURL = cfg.LLM.BaseURL
	cfg.TTS.BaseURL = cfg.LLM.BaseURL
	cfg.LLM.APIKey = "private-marker"
	request(t, "PUT", base+"/config", cfg, 200)
	send, read, _ := connectCore(t, base)
	for _, kind := range []string{"asr", "llm", "tts"} {
		for _, shouldFail := range []bool{true, false} {
			fail.Store(shouldFail)
			send("provider.check", map[string]string{"kind": kind})
			got := read("provider.result").Data
			if got.Kind != kind || got.OK == shouldFail || (shouldFail && got.Message == "") {
				t.Fatalf("%s check failed to report status", kind)
			}
		}
	}
	if got := request(t, "GET", base+"/sessions", nil, 200); strings.TrimSpace(string(got)) != "[]" {
		t.Fatal("checks wrote history")
	}
	bad := cfg
	bad.LLM.Provider = "private-marker"
	request(t, "PUT", base+"/config", bad, 400)
	bad = cfg
	bad.LLM.BaseURL = "invalid-url"
	request(t, "PUT", base+"/config", bad, 400)
	bad.LLM.BaseURL = "http://127.0.0.1:65536/v1"
	request(t, "PUT", base+"/config", bad, 400)
	bad = cfg
	bad.ASR.BaseURL = "https://example.invalid/?key=private-marker"
	request(t, "PUT", base+"/config", bad, 400)
	if !bytes.Contains(request(t, "GET", base+"/config", nil, 200), []byte(mock.URL)) {
		t.Fatal("previous config lost")
	}
	// A new connection uses the runtime left in place by the failed saves.
	send, read, _ = connectCore(t, base)
	send("session.start", nil)
	id := read("session.status").Data.ID
	send("chat.send", map[string]any{"text": "my answer", "text_only": true})
	read("chat.accepted")
	if read("llm.delta").Data.Text != "follow-up" {
		t.Fatal("no follow-up")
	}
	read("llm.done")
	send("session.end", nil)
	read("session.idle")
	read("score.result")
	if synthesis.Load() != 2 {
		t.Fatal("text-only exercise called TTS")
	}
	var detail sessionDetailResponse
	if err := json.Unmarshal(request(t, "GET", base+"/sessions/"+id, nil, 200), &detail); err != nil || len(detail.Messages) != 2 || detail.Messages[0].Text != "my answer" || detail.Messages[1].Text != "follow-up" {
		t.Fatal("unexpected practice history")
	}
}

func TestProviderCheckChatSingleAttempt(t *testing.T) {
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1, 3:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After-Ms", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"message":"private-marker"}}`)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer mock.Close()
	base := serveCore(t, t.TempDir()+"/config.yaml")
	cfg := config.Config{LLM: config.LLMConfig{BaseURL: mock.URL + "/v1", Model: "local"}}
	request(t, "PUT", base+"/config", cfg, 200)
	send, read, _ := connectCore(t, base)
	check := map[string]string{"kind": "llm"}
	send("provider.check", check)
	if got := read("provider.result").Data; got.OK || got.Kind != "llm" || !strings.Contains(got.Message, "额度") || calls.Load() != 1 {
		t.Fatalf("expected one rate-limited check, got %+v after %d calls", got, calls.Load())
	}
	send("provider.check", check)
	if got := read("provider.result").Data; !got.OK || calls.Load() != 2 {
		t.Fatal("explicit retry did not succeed")
	}
	// A check must not change the adapter's retry policy for a real turn.
	send("session.start", nil)
	read("session.status")
	send("chat.send", map[string]any{"text": "answer", "text_only": true})
	read("chat.accepted")
	read("llm.delta")
	read("llm.done")
	if calls.Load() != 4 {
		t.Fatalf("expected a transient failure then a successful reply, got %d calls", calls.Load())
	}
}

func TestProviderChecksValidateAudioResponses(t *testing.T) {
	for _, tc := range []struct {
		name, kind, provider, contentType, body string
		ok                                      bool
	}{
		{"missing text", "asr", "openai", "application/json", `{}`, false},
		{"null text", "asr", "openai", "application/json", `{"text":null}`, false},
		{"nonstring text", "asr", "openai", "application/json", `{"text":123}`, false},
		{"silent text", "asr", "openai", "application/json", `{"text":""}`, true},
		{"missing channels", "asr", "deepgram", "application/json", `{"results":{}}`, false},
		{"missing alternatives", "asr", "deepgram", "application/json", `{"results":{"channels":[{}]}}`, false},
		{"missing transcript", "asr", "deepgram", "application/json", `{"results":{"channels":[{"alternatives":[{}]}]}}`, false},
		{"silence", "asr", "deepgram", "application/json", `{"results":{"channels":[{"alternatives":[{"transcript":""}]}]}}`, true},
		{"empty audio", "tts", "openai", "audio/pcm", "", false},
		{"odd length", "tts", "elevenlabs", "audio/pcm", "\x00\x01\x02", false},
		{"web page", "tts", "openai", "text/html; charset=utf-8", "<html>", false},
		{"JSON error", "tts", "elevenlabs", "application/json", `{}`, false},
		{"compressed audio", "tts", "openai", "audio/mpeg", "ID3abc", false},
		{"container audio", "tts", "elevenlabs", "audio/wav", "RIFFabcdWAVE", false},
		{"raw audio", "tts", "openai", "application/octet-stream", "\x00\x01", true},
		{"raw audio with parameters", "tts", "elevenlabs", "audio/pcm; rate=24000", "\x00\x01", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				io.WriteString(w, tc.body)
			}))
			defer mock.Close()
			base := serveCore(t, t.TempDir()+"/config.yaml")
			cfg := config.Config{}
			if tc.kind == "asr" {
				cfg.ASR = config.ASRConfig{Provider: tc.provider, BaseURL: mock.URL}
			} else {
				cfg.TTS = config.TTSConfig{Provider: tc.provider, BaseURL: mock.URL, Voice: "example"}
			}
			request(t, "PUT", base+"/config", cfg, 200)
			send, read, _ := connectCore(t, base)
			send("provider.check", map[string]string{"kind": tc.kind})
			got := read("provider.result").Data
			if got.Kind != tc.kind || got.OK != tc.ok || (!got.OK && got.Message == "") {
				t.Fatalf("%s check reported ok=%t, want %t with guidance on failure", tc.kind, got.OK, tc.ok)
			}
		})
	}
}

func TestProviderChecksRejectUnconfiguredAndMalformedResponses(t *testing.T) {
	base := serveCore(t, t.TempDir()+"/config.yaml")
	send, read, _ := connectCore(t, base)
	checkFailures := func() {
		t.Helper()
		for _, kind := range []string{"asr", "llm", "tts"} {
			send("provider.check", map[string]string{"kind": kind})
			result := read("provider.result").Data
			if result.Kind != kind || result.OK || result.Message == "" {
				t.Errorf("false positive for %s", kind)
			}
		}
	}
	checkFailures()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":"private-marker"}`)
	}))
	defer mock.Close()
	cfg := config.Config{}
	cfg.LLM.Model = "test"
	cfg.LLM.BaseURL = mock.URL + "/v1"
	cfg.ASR.BaseURL = cfg.LLM.BaseURL
	cfg.TTS.BaseURL = cfg.LLM.BaseURL
	request(t, "PUT", base+"/config", cfg, 200)
	send, read, _ = connectCore(t, base)
	checkFailures()
	// Test the same response handling with the native adapters.
	cfg.LLM.Provider = "anthropic"
	cfg.ASR.Provider = "deepgram"
	cfg.TTS.Provider = "elevenlabs"
	cfg.TTS.Voice = "voice"
	request(t, "PUT", base+"/config", cfg, 200)
	send, read, _ = connectCore(t, base)
	checkFailures()
}

func TestProviderCheckIsIndependentAndCancelledOnDisconnect(t *testing.T) {
	entered := make(chan struct{}, 2)
	cancelled := make(chan struct{}, 2)
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/v1/audio/speech" {
			calls.Add(1)
			entered <- struct{}{}
			select {
			case <-r.Context().Done():
				cancelled <- struct{}{}
			case <-time.After(5 * time.Second):
				t.Error("check did not stop on disconnect")
			}
			return
		}
		http.Error(w, "private-marker", 403)
	}))
	defer mock.Close()
	base := serveCore(t, t.TempDir()+"/config.yaml")
	cfg := config.Config{}
	cfg.LLM.Model = "test"
	cfg.LLM.BaseURL = mock.URL + "/v1"
	cfg.TTS.BaseURL = cfg.LLM.BaseURL
	request(t, "PUT", base+"/config", cfg, 200)
	send, read, closeSocket := connectCore(t, base)
	send("provider.check", map[string]string{"kind": "tts"})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("synthesis check not started")
	}
	send("provider.check", map[string]string{"kind": "tts"})
	send("provider.check", map[string]string{"kind": "llm"})
	if got := read("provider.result").Data; got.Kind != "llm" || got.OK || !strings.Contains(got.Message, "认证") {
		t.Fatal("concurrent check lost its error")
	}
	send("session.start", nil)
	read("session.status")
	send("chat.send", map[string]any{"text": "hello", "text_only": true})
	read("chat.accepted")
	if got := read("error").Data; got.Kind != "llm" || !strings.Contains(got.Message, "认证") {
		t.Fatal("missing safe error on actual request")
	}
	send("session.end", nil)
	read("session.idle")
	read("error") // scoring also failed
	closeSocket()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("check survived disconnect")
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate check reached provider")
	}
}

func TestProviderCheckSpeechSingleAttempt(t *testing.T) {
	for _, kind := range []string{"asr", "tts"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if calls.Add(1) == 1 {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Retry-After-Ms", "5")
					w.WriteHeader(http.StatusTooManyRequests)
					io.WriteString(w, `{"error":{"message":"private-marker"}}`)
					return
				}
				switch r.URL.Path {
				case "/v1/audio/transcriptions":
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"text":""}`)
				case "/v1/audio/speech":
					w.Header().Set("Content-Type", "audio/pcm")
					w.Write([]byte{0, 1})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer mock.Close()
			base := serveCore(t, t.TempDir()+"/config.yaml")
			cfg := config.Config{}
			cfg.TTS.BaseURL = mock.URL + "/v1"
			cfg.ASR.BaseURL = mock.URL + "/v1"
			request(t, "PUT", base+"/config", cfg, 200)
			send, read, _ := connectCore(t, base)
			check := map[string]string{"kind": kind}
			send("provider.check", check)
			got := read("provider.result").Data
			if got.Kind != kind || got.OK || !strings.Contains(got.Message, "额度") || calls.Load() != 1 {
				t.Fatalf("expected a single rate-limited check, got ok=%t after %d calls", got.OK, calls.Load())
			}
			send("provider.check", check)
			if got := read("provider.result").Data; got.Kind != kind || !got.OK || calls.Load() != 2 {
				t.Fatal("explicit retry did not succeed")
			}
		})
	}
}

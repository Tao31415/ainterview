package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Tao31415/ainterview/core/internal/config"
)

type configMock struct {
	url        string
	reply      string
	mu         sync.Mutex
	models     []string
	auths      []string
	chats      int
	evaluators int
	speech     int
	asr        int
}

func newConfigMock(t *testing.T, reply string) *configMock {
	t.Helper()
	m := &configMock{reply: reply}
	srv := httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(srv.Close)
	m.url = srv.URL
	return m
}

func (m *configMock) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.auths = append(m.auths, r.Header.Get("Authorization"))
	m.mu.Unlock()
	switch r.URL.Path {
	case "/v1/chat/completions":
		var request struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &request)
		m.mu.Lock()
		m.models = append(m.models, request.Model)
		if bytes.Contains(body, []byte("evaluator")) {
			m.evaluators++
		} else {
			m.chats++
		}
		m.mu.Unlock()
		reply := m.reply
		if bytes.Contains(body, []byte("evaluator")) {
			reply = `{"overall":91,"dimensions":[]}`
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", reply)
	case "/v1/audio/speech":
		m.mu.Lock()
		m.speech++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "audio/pcm")
		w.Write(bytes.Repeat([]byte{1, 2}, 2400))
	case "/v1/audio/transcriptions":
		m.mu.Lock()
		m.asr++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"text":""}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (m *configMock) snapshot() (chats, evaluators, speech, asr int, models, auths []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.chats, m.evaluators, m.speech, m.asr, append([]string{}, m.models...), append([]string{}, m.auths...)
}

type duplexConn struct {
	t    *testing.T
	ctx  context.Context
	conn *websocket.Conn
}

func connectDuplex(t *testing.T, base string) *duplexConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/ws?audio=pcm", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	d := &duplexConn{t: t, ctx: ctx, conn: c}
	if ev := d.readText(); ev.Type != "hello" {
		t.Fatalf("got %q, want hello", ev.Type)
	}
	if ev := d.readText(); ev.Type != "session.snapshot" {
		t.Fatalf("got %q, want session.snapshot", ev.Type)
	}
	return d
}

func (d *duplexConn) send(kind string, data any) {
	d.t.Helper()
	if err := wsjson.Write(d.ctx, d.conn, map[string]any{"type": kind, "data": data}); err != nil {
		d.t.Fatal(err)
	}
}

// readText skips binary audio frames and returns the next JSON event.
func (d *duplexConn) readText() checkEvent {
	d.t.Helper()
	for {
		typ, data, err := d.conn.Read(d.ctx)
		if err != nil {
			d.t.Fatal(err)
		}
		if typ == websocket.MessageBinary {
			continue
		}
		var ev checkEvent
		if json.Unmarshal(data, &ev) != nil {
			d.t.Fatalf("invalid event: %s", data)
		}
		return ev
	}
}

func (d *duplexConn) expect(want string) checkEvent {
	d.t.Helper()
	ev := d.readText()
	if ev.Type != want {
		d.t.Fatalf("got %q, want %s", ev.Type, want)
	}
	return ev
}

func (d *duplexConn) expectBinary() {
	d.t.Helper()
	for {
		typ, data, err := d.conn.Read(d.ctx)
		if err != nil {
			d.t.Fatal(err)
		}
		if typ == websocket.MessageBinary {
			if len(data) == 0 {
				d.t.Fatal("empty audio frame")
			}
			return
		}
		var ev checkEvent
		if json.Unmarshal(data, &ev) != nil {
			d.t.Fatalf("invalid event: %s", data)
		}
		d.t.Fatalf("got %q while waiting for audio", ev.Type)
	}
}

func (d *duplexConn) practice(answer string) string {
	d.t.Helper()
	d.send("session.start", nil)
	id := d.expect("session.status").Data.ID
	d.send("chat.send", map[string]any{"text": answer})
	d.expect("chat.accepted")
	if delta := d.expect("llm.delta").Data.Text; delta == "" {
		d.t.Fatal("empty reply")
	}
	d.expect("llm.done")
	d.expectBinary()
	d.send("session.end", map[string]any{"session_id": id})
	d.expect("session.idle")
	d.expect("score.result")
	return id
}

func TestConfigSaveFailureKeepsRuntimeAndConnections(t *testing.T) {
	oldMock := newConfigMock(t, "old reply")
	newMock := newConfigMock(t, "new reply")
	configDir := t.TempDir()
	cfgPath := configDir + "/config.yaml"
	dataDir := t.TempDir()
	oldCfg := &config.Config{
		LLM: config.LLMConfig{Provider: "openai", BaseURL: oldMock.url + "/v1", Model: "old-model", APIKey: "old-llm-private-marker"},
		ASR: config.ASRConfig{Provider: "openai", BaseURL: oldMock.url + "/v1", Model: "old-asr", APIKey: "old-asr-private-marker"},
		TTS: config.TTSConfig{Provider: "openai", BaseURL: oldMock.url + "/v1", Model: "old-tts", APIKey: "old-tts-private-marker", Voice: "old-voice", Format: "pcm", SampleRate: 24000, PlaybackMode: "whole"},
		VAD: config.VADConfig{Threshold: 500, SilenceMS: 600, SampleRate: 16000},
	}
	if err := config.Save(cfgPath, oldCfg); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	base, stop := startCoreInDir(t, cfgPath, dataDir)
	oldConn := connectDuplex(t, base)

	newCfg := *oldCfg
	newCfg.LLM.BaseURL = newMock.url + "/v1"
	newCfg.LLM.Model = "new-model"
	newCfg.ASR.BaseURL = newMock.url + "/v1"
	newCfg.TTS.BaseURL = newMock.url + "/v1"
	newCfg.TTS.Voice = "new-voice"

	invalid := []struct {
		name, message string
		edit          func(*config.Config)
		status        int
	}{
		{"port 65536", "端口范围为 1–65535", func(c *config.Config) { c.LLM.BaseURL = "http://127.0.0.1:65536/v1" }, 400},
		{"account in url", "不含账号", func(c *config.Config) { c.ASR.BaseURL = "http://user:old-llm-private-marker@127.0.0.1:9999/v1" }, 400},
		{"query in url", "查询参数", func(c *config.Config) { c.TTS.BaseURL = "http://127.0.0.1:9999/v1?key=private-marker" }, 400},
		{"vad sample rate", "vad.sample_rate 仅支持 8000、12000、16000、24000 或 48000 Hz", func(c *config.Config) { c.VAD.SampleRate = 44100 }, 400},
		{"tts format", "tts.format 仅支持 pcm", func(c *config.Config) { c.TTS.Format = "mp3" }, 400},
		{"invalid provider with key", "模型配置有误，请检查服务商名称和地址", func(c *config.Config) { c.LLM.Provider = "old-llm-private-marker" }, 400},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			bad := newCfg
			tc.edit(&bad)
			body := request(t, "PUT", base+"/config", bad, tc.status)
			if !strings.Contains(string(body), tc.message) {
				t.Fatalf("missing guidance %q in %q", tc.message, body)
			}
			if got := string(request(t, "GET", base+"/config", nil, 200)); !strings.Contains(got, oldMock.url) || strings.Contains(got, newMock.url) {
				t.Fatalf("runtime config changed after %s: %s", tc.name, got)
			}
			if after, err := os.ReadFile(cfgPath); err != nil || !bytes.Equal(after, saved) {
				t.Fatalf("config file changed after %s: %v", tc.name, err)
			}
		})
	}

	// Make the configuration directory read-only so the next valid save fails
	// while SQLite in its separate data directory remains usable.
	if err := os.Chmod(configDir, 0o500); err != nil {
		t.Fatal(err)
	}
	restore := func() {
		if err := os.Chmod(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	defer restore()
	body := request(t, "PUT", base+"/config", newCfg, 500)
	if !strings.Contains(string(body), "无法写入配置文件，请检查目录权限") {
		t.Fatalf("write failure guidance missing: %s", body)
	}
	if after, err := os.ReadFile(cfgPath); err != nil || !bytes.Equal(after, saved) {
		t.Fatalf("config file changed after failed write: %v", err)
	}

	// Both the connection opened before the failed saves and a new connection
	// still complete audio practice with the original provider.
	oldConn.practice("old connection answer")
	newConn := connectDuplex(t, base)
	newConn.practice("new connection answer")
	chats, evaluators, speech, asr, models, auths := oldMock.snapshot()
	if chats != 2 || evaluators != 2 || speech != 2 || asr != 0 {
		t.Fatalf("old provider calls: chats=%d evaluators=%d speech=%d asr=%d", chats, evaluators, speech, asr)
	}
	for _, model := range models {
		if model != "old-model" {
			t.Fatalf("old connection used unexpected model %q", model)
		}
	}
	for _, auth := range auths {
		if auth != "Bearer old-llm-private-marker" && auth != "Bearer old-tts-private-marker" {
			t.Fatalf("unexpected old provider authorization %q", auth)
		}
	}
	if chats, evaluators, speech, asr, _, _ := newMock.snapshot(); chats+evaluators+speech+asr != 0 {
		t.Fatalf("failed saves reached new provider: chats=%d evaluators=%d speech=%d asr=%d", chats, evaluators, speech, asr)
	}

	// A restart still reads the original file and works with the old config.
	restore()
	stop()
	restarted, stopRestart := startCoreInDir(t, cfgPath, dataDir)
	defer stopRestart()
	if got := string(request(t, "GET", restarted+"/config", nil, 200)); !strings.Contains(got, oldMock.url) || strings.Contains(got, newMock.url) {
		t.Fatalf("restart did not keep original config: %s", got)
	}
	keptOld := connectDuplex(t, restarted)
	keptOld.practice("restarted old answer")

	// A corrected save succeeds. The kept connection continues with the old
	// config; only a new connection uses the new one.
	response := request(t, "PUT", restarted+"/config", newCfg, 200)
	if bytes.Contains(response, []byte("private-marker")) {
		t.Fatalf("save response exposed a credential: %s", response)
	}
	if got := string(request(t, "GET", restarted+"/config", nil, 200)); !strings.Contains(got, newMock.url) || !strings.Contains(got, `"api_key_set":true`) {
		t.Fatalf("updated config not visible: %s", got)
	}
	keptOld.practice("kept old answer")
	hitsOldBeforeNew := newMockHits(t, newMock)
	if hitsOldBeforeNew.chats != 0 || hitsOldBeforeNew.speech != 0 || hitsOldBeforeNew.asr != 0 {
		t.Fatalf("kept old connection reached new provider: %+v", hitsOldBeforeNew)
	}
	fresh := connectDuplex(t, restarted)
	fresh.practice("fresh new answer")

	chats, evaluators, speech, _, models, _ = newMock.snapshot()
	if chats != 1 || evaluators != 1 || speech != 1 {
		t.Fatalf("new provider calls: chats=%d evaluators=%d speech=%d", chats, evaluators, speech)
	}
	if models[0] != "new-model" {
		t.Fatalf("new connection used model %q", models[0])
	}

	// The corrected file also survives the next restart.
	stopRestart()
	restartedAgain, stopAgain := startCoreInDir(t, cfgPath, dataDir)
	defer stopAgain()
	if got := string(request(t, "GET", restartedAgain+"/config", nil, 200)); !strings.Contains(got, newMock.url) || strings.Contains(got, oldMock.url) {
		t.Fatalf("restart did not keep corrected config: %s", got)
	}
}

type mockHits struct {
	chats, evaluators, speech, asr int
}

func newMockHits(t *testing.T, m *configMock) mockHits {
	t.Helper()
	chats, evaluators, speech, asr, _, _ := m.snapshot()
	return mockHits{chats, evaluators, speech, asr}
}

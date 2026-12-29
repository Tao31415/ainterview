package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

const firstCondition = "必须使用离线节点甲七。"
const recallQuestion = "还记得最初的限制吗？"
const recallReply = "离线节点甲七如何同步？"

type contextRequest struct {
	Model, System string
	Messages      []model.Message
	wireRunes     int
}

// Observe the provider's actual HTTP request, including any text added outside
// session. Generate the specific follow-up only from material on this request.
func contextProvider(t *testing.T, provider string) (string, <-chan contextRequest) {
	t.Helper()
	requests := make(chan contextRequest, 32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req contextRequest
		body, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(body, &req) != nil {
			http.Error(w, "bad JSON", 400)
			return
		}
		if provider == "anthropic" {
			if r.URL.Path != "/v1/messages" || req.System == "" {
				http.Error(w, "bad messages", 400)
				return
			}
		} else {
			if r.URL.Path != "/v1/chat/completions" || len(req.Messages) == 0 || req.Messages[0].Role != "system" {
				http.Error(w, "bad chat", 400)
				return
			}
			req.System = req.Messages[0].Content
			req.Messages = req.Messages[1:]
		}
		req.wireRunes = utf8.RuneCount(body)
		select {
		case requests <- req:
		default:
			http.Error(w, "unexpected extra request", http.StatusBadRequest)
			return
		}
		answer := "继续说明。"
		switch {
		case strings.HasPrefix(req.System, "You are an evaluator"):
			answer = `{"overall":81}`
		case len(req.Messages) == 0:
			answer = "介绍项目。"
		case req.Messages[len(req.Messages)-1].Content == recallQuestion && strings.Contains(req.System, firstCondition):
			answer = recallReply
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if provider == "anthropic" {
			fmt.Fprintf(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":%q}}\n\n", answer)
		} else {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", answer)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1", requests
}

func contextCore(t *testing.T, dir string, cfg *config.Config) (string, func()) {
	t.Helper()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EnsurePracticeConfig(cfg.Interview); err != nil {
		t.Fatal(err)
	}
	conversation, err := restoreConversation(store)
	if err != nil {
		t.Fatal(err)
	}
	app := &coreApp{conversation: conversation}
	if err := app.rebuild(cfg); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.routes(store))
	stop := sync.OnceFunc(func() { srv.Close(); store.Close() })
	t.Cleanup(stop)
	return srv.URL, stop
}

func TestContextProviderReplayAndIsolation(t *testing.T) {
	for _, provider := range []string{"openai-compatible", "anthropic"} {
		t.Run(provider, func(t *testing.T) {
			t.Setenv("OPENAI_API_KEY", "")
			dir := t.TempDir()
			endpoint, requests := contextProvider(t, provider)
			cfg := config.Default()
			cfg.LLM = config.LLMConfig{Provider: provider, BaseURL: endpoint, Model: "local-dialog"}
			cfg.Interview.Persona = "面试官原角色"
			base, stop := contextCore(t, dir, cfg)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var conn *websocket.Conn
			var history []model.Message
			read := func(want string) checkEvent {
				t.Helper()
				var ev checkEvent
				if err := wsjson.Read(ctx, conn, &ev); err != nil {
					t.Fatal(err)
				}
				if ev.Type != want {
					t.Fatalf("expected %s, got %s (%s)", want, ev.Type, ev.Data.Kind)
				}
				return ev
			}
			send := func(kind string, data any) {
				t.Helper()
				if err := wsjson.Write(ctx, conn, map[string]any{"type": kind, "data": data}); err != nil {
					t.Fatal(err)
				}
			}
			connect := func(id string) {
				t.Helper()
				c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/ws", nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.CloseNow() })
				conn = c
				conn.SetReadLimit(1 << 20)
				read("hello")
				var snap struct {
					Type string
					Data transport.SessionSnapshotData
				}
				if err := wsjson.Read(ctx, conn, &snap); err != nil {
					t.Fatal(err)
				}
				if snap.Type != "session.snapshot" || snap.Data.SessionID != id || snap.Data.Control != (id != "") || len(snap.Data.Messages) != len(history) {
					t.Fatal("incorrect restored snapshot or controller")
				}
				for i, m := range snap.Data.Messages {
					if m.Role != history[i].Role || m.Text != history[i].Content {
						t.Fatalf("snapshot changed at %d", i)
					}
				}
			}
			receiveRequest := func() contextRequest {
				t.Helper()
				select {
				case req := <-requests:
					return req
				case <-ctx.Done():
					t.Fatal(ctx.Err())
					return contextRequest{}
				}
			}
			var maxText, maxOverhead int
			next := func() contextRequest {
				t.Helper()
				req := receiveRequest()
				if req.Model != "local-dialog" || !strings.HasPrefix(req.System, "面试官原角色") {
					t.Fatal("wrong model or session practice")
				}
				size := utf8.RuneCountInString(req.System)
				for _, m := range req.Messages {
					if strings.ContainsRune(m.Content, utf8.RuneError) {
						t.Fatal("broken message text")
					}
					size += utf8.RuneCountInString(m.Content)
				}
				// Allow a separate JSON/role margin for these fixed fixtures.
				// This is not a provider token limit.
				if size > 8192 || req.wireRunes-size > 1024 || strings.ContainsRune(req.System, utf8.RuneError) {
					t.Fatalf("invalid request: %d text, %d wire runes", size, req.wireRunes)
				}
				maxText = max(maxText, size)
				maxOverhead = max(maxOverhead, req.wireRunes-size)
				return req
			}
			start := func() string {
				t.Helper()
				send("session.start", map[string]string{"opening_mode": "text"})
				id := read("session.status").Data.ID
				read("session.status")
				req := next()
				if id == "" || len(req.Messages) != 0 || strings.Contains(req.System, "Earlier key points:") {
					t.Fatal("opening inherited prior content")
				}
				history = []model.Message{{Role: "assistant", Content: "介绍项目。"}}
				return id
			}
			answer := func(text, want string) contextRequest {
				t.Helper()
				send("chat.send", map[string]any{"text": text, "text_only": true})
				if read("chat.accepted").Data.Text != text {
					t.Fatal("modified receipt")
				}
				reply := read("llm.delta").Data.Text
				read("llm.done")
				if reply != want {
					t.Fatalf("unexpected follow-up %q", reply)
				}
				req := next()
				history = append(history, model.Message{Role: "user", Content: text})
				n := len(req.Messages)
				if n == 0 || n > len(history) || !slices.Equal(req.Messages, history[len(history)-n:]) {
					t.Fatal("recent messages are not the intact ordered suffix")
				}
				history = append(history, model.Message{Role: "assistant", Content: reply})
				return req
			}
			connect("")
			id := start()
			first := strings.Repeat("初始背景。", 360) + firstCondition
			if r := answer(first, "继续说明。"); len(r.Messages) != 2 || strings.Contains(r.System, firstCondition) {
				t.Fatal("first answer duplicated")
			}
			for i := range 14 {
				answer(fmt.Sprintf("材料甲%02d。", i)+strings.Repeat("观测🪴", 303), "继续说明。")
			}
			recall := func() {
				t.Helper()
				req := answer(recallQuestion, recallReply)
				if !strings.Contains(req.System, "Earlier key points:") || strings.Count(req.System, firstCondition) != 1 || len(req.Messages) < 2 {
					t.Fatal("missing anchor or recent history")
				}
				for _, m := range req.Messages {
					if m.Content == first {
						t.Fatal("first answer never evicted")
					}
				}
			}
			recall()
			conn.Close(websocket.StatusNormalClosure, "")
			connect(id)
			recall()
			conn.Close(websocket.StatusNormalClosure, "")
			stop()
			base, _ = contextCore(t, dir, cfg)
			connect(id)
			recall()
			send("session.end", map[string]string{"session_id": id})
			read("session.idle")
			read("score.result")
			if score := receiveRequest(); !slices.Equal(score.Messages, history) || strings.Contains(score.System, "Earlier key points:") {
				t.Fatal("scoring did not receive full history")
			}
			var detail sessionDetailResponse
			if err := json.Unmarshal(request(t, "GET", base+"/sessions/"+id, nil, 200), &detail); err != nil || len(detail.Messages) != len(history) {
				t.Fatal("missing history")
			}
			for i, m := range detail.Messages {
				if m.Role != history[i].Role || m.Text != history[i].Content {
					t.Fatalf("history changed at %d", i)
				}
			}
			if start() == id {
				t.Fatal("new session reused id")
			}
			req := answer(recallQuestion, "继续说明。")
			if len(req.Messages) != 2 || req.System != cfg.Interview.SystemPrompt() {
				t.Fatal("cross-session leakage")
			}
			t.Logf("maximum input %d runes, maximum JSON overhead %d runes", maxText, maxOverhead)
		})
	}
}

func TestContextUnreadableActiveHistory(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartSession(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if c, err := restoreConversation(store); c != nil || err == nil {
		t.Fatal("restored a writable conversation with unreadable history")
	}
}

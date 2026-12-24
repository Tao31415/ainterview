package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestAnthropicStreamChat(t *testing.T) {
	var gotPath, gotKey, gotVersion string
	var gotReq anthropicRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\n")
		fmt.Fprint(w, `data: {"type":"message_start"}`+"\n\n")
		fmt.Fprint(w, "event: content_block_delta\n")
		fmt.Fprint(w, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"Hello"}}`+"\n\n")
		fmt.Fprint(w, "event: content_block_delta\n")
		fmt.Fprint(w, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":" 世界"}}`+"\n\n")
		fmt.Fprint(w, "event: message_stop\n")
		fmt.Fprint(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer server.Close()

	client, err := NewAnthropicLLM(config.LLMConfig{
		BaseURL: server.URL + "/v1",
		Model:   "claude-test",
		APIKey:  "sk-ant-test",
	})
	if err != nil {
		t.Fatalf("NewAnthropicLLM: %v", err)
	}
	var deltas []string
	err = client.StreamChat(context.Background(), "system prompt", []Message{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
		{Role: "user", Content: "again"},
	}, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	if gotPath != "/v1/messages" {
		t.Fatalf("path = %q, want /v1/messages", gotPath)
	}
	if gotKey != "sk-ant-test" || gotVersion != anthropicVersion {
		t.Fatalf("headers: key=%q version=%q", gotKey, gotVersion)
	}
	if gotReq.Model != "claude-test" || !gotReq.Stream || gotReq.System != "system prompt" || gotReq.MaxTokens <= 0 {
		t.Fatalf("unexpected request: %+v", gotReq)
	}
	if len(gotReq.Messages) != 3 || gotReq.Messages[0].Role != "user" ||
		gotReq.Messages[1].Role != "assistant" || gotReq.Messages[2].Content != "again" {
		t.Fatalf("unexpected messages: %+v", gotReq.Messages)
	}
	if strings.Join(deltas, "") != "Hello 世界" || len(deltas) != 2 {
		t.Fatalf("deltas = %#v", deltas)
	}
}

func TestAnthropicErrors(t *testing.T) {
	t.Run("http status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "overloaded", http.StatusTooManyRequests)
		}))
		defer server.Close()
		client, err := NewAnthropicLLM(config.LLMConfig{BaseURL: server.URL, Model: "claude-test"})
		if err != nil {
			t.Fatalf("NewAnthropicLLM: %v", err)
		}
		err = client.StreamChat(context.Background(), "", []Message{{Role: "user", Content: "hi"}}, func(string) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "overloaded") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("stream event", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, "event: error\n")
			fmt.Fprint(w, `data: {"type":"error","error":{"type":"overloaded_error","message":"try later"}}`+"\n\n")
		}))
		defer server.Close()
		client, err := NewAnthropicLLM(config.LLMConfig{BaseURL: server.URL, Model: "claude-test"})
		if err != nil {
			t.Fatalf("NewAnthropicLLM: %v", err)
		}
		err = client.StreamChat(context.Background(), "", []Message{{Role: "user", Content: "hi"}}, func(string) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "try later") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("missing model", func(t *testing.T) {
		if _, err := NewAnthropicLLM(config.LLMConfig{}); err == nil {
			t.Fatal("expected error for missing model")
		}
	})
}

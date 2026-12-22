package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestLLMClientStreamsChat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, frag := range []string{"Hello", ", ", "world"} {
			chunk := fmt.Sprintf(
				`data: {"id":"m","object":"chat.completion.chunk","created":1,"model":"test","choices":[{"index":0,"delta":{"content":%q},"finish_reason":null}]}`+"\n\n",
				frag,
			)
			_, _ = w.Write([]byte(chunk))
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(srv.Close)

	client := NewLLMClient(config.LLMConfig{
		BaseURL: srv.URL,
		Model:   "test",
	})

	var got string
	err := client.StreamChat(context.Background(), "system", []Message{{Role: "user", Content: "user"}}, func(delta string) error {
		got += delta
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	if got != "Hello, world" {
		t.Fatalf("expected 'Hello, world', got %q", got)
	}
}

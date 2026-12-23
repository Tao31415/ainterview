package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestTTSClientSynthesizesPCM(t *testing.T) {
	var gotInput, gotModel, gotVoice, gotFormat string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/speech" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Input          string `json:"input"`
			Model          string `json:"model"`
			Voice          string `json:"voice"`
			ResponseFormat string `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		gotInput, gotModel, gotVoice, gotFormat = body.Input, body.Model, body.Voice, body.ResponseFormat
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write([]byte{0x01, 0x02, 0x03})
	}))
	t.Cleanup(srv.Close)

	client := NewTTSClient(config.TTSConfig{
		BaseURL: srv.URL,
		Model:   "tts-1",
		Voice:   "alloy",
		Format:  "pcm",
	})
	audioData, err := client.Synthesize(context.Background(), "hello")
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if gotInput != "hello" || gotModel != "tts-1" || gotVoice != "alloy" || gotFormat != "pcm" {
		t.Fatalf("unexpected speech request: input=%q model=%q voice=%q format=%q", gotInput, gotModel, gotVoice, gotFormat)
	}
	if string(audioData) != string([]byte{0x01, 0x02, 0x03}) {
		t.Fatalf("unexpected audio data: %v", audioData)
	}
}

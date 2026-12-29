package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestElevenLabsSynthesizeAndStream(t *testing.T) {
	audio := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	var gotPath, gotFormat, gotKey, gotAccept string
	var gotReq struct {
		Text    string `json:"text"`
		ModelID string `json:"model_id"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotFormat = r.URL.Query().Get("output_format")
		gotKey = r.Header.Get("xi-api-key")
		gotAccept = r.Header.Get("Accept")
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "audio/pcm")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write(audio[:4])
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = w.Write(audio[4:])
	}))
	defer server.Close()

	client, err := NewElevenLabsTTS(config.TTSConfig{
		BaseURL:    server.URL + "/v1",
		Model:      "eleven_test_model",
		Voice:      "voice123",
		Format:     "pcm",
		SampleRate: 24000,
		APIKey:     "sk-el-test",
	})
	if err != nil {
		t.Fatalf("NewElevenLabsTTS: %v", err)
	}
	whole, err := client.Synthesize(context.Background(), "hello")
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if !bytes.Equal(whole, audio) {
		t.Fatalf("audio = %v, want %v", whole, audio)
	}

	streamer, ok := client.(StreamingTTS)
	if !ok {
		t.Fatal("ElevenLabsTTS should implement StreamingTTS")
	}
	var chunks [][]byte
	err = streamer.StreamSynthesize(context.Background(), "hello", func(chunk []byte) error {
		chunks = append(chunks, append([]byte(nil), chunk...))
		return nil
	})
	if err != nil {
		t.Fatalf("StreamSynthesize: %v", err)
	}
	if len(chunks) == 0 || !bytes.Equal(bytes.Join(chunks, nil), audio) {
		t.Fatalf("chunks = %v", chunks)
	}
	if gotPath != "/v1/text-to-speech/voice123" || gotFormat != "pcm_24000" {
		t.Fatalf("path=%q format=%q", gotPath, gotFormat)
	}
	if gotKey != "sk-el-test" || gotAccept != "audio/pcm" {
		t.Fatalf("headers: key=%q accept=%q", gotKey, gotAccept)
	}
	if gotReq.Text != "hello" || gotReq.ModelID != "eleven_test_model" {
		t.Fatalf("request = %+v", gotReq)
	}
}

func TestElevenLabsValidationAndError(t *testing.T) {
	if _, err := NewElevenLabsTTS(config.TTSConfig{}); err == nil {
		t.Fatal("expected error for missing voice")
	}
	if _, err := NewElevenLabsTTS(config.TTSConfig{Voice: "v", SampleRate: 12345}); err == nil {
		t.Fatal("expected error for unsupported sample rate")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "quota exceeded", http.StatusPaymentRequired)
	}))
	defer server.Close()
	client, err := NewElevenLabsTTS(config.TTSConfig{BaseURL: server.URL, Voice: "v", SampleRate: 24000})
	if err != nil {
		t.Fatalf("NewElevenLabsTTS: %v", err)
	}
	_, err = client.Synthesize(context.Background(), "hello")
	if err == nil || !strings.Contains(err.Error(), "402") || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("error = %v", err)
	}

	t.Run("callback error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "audio/pcm")
			_, _ = w.Write([]byte{1, 2})
		}))
		defer server.Close()
		client, err := NewElevenLabsTTS(config.TTSConfig{BaseURL: server.URL, Voice: "v", SampleRate: 24000})
		if err != nil {
			t.Fatalf("NewElevenLabsTTS: %v", err)
		}
		streamer := client.(StreamingTTS)
		err = streamer.StreamSynthesize(context.Background(), "hello", func([]byte) error {
			return fmt.Errorf("stop")
		})
		if err == nil || err.Error() != "stop" {
			t.Fatalf("error = %v", err)
		}
	})
}

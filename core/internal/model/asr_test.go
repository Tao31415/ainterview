package model

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestASRClientTranscribesWAV(t *testing.T) {
	var gotModel string
	var gotFile []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		gotModel = r.FormValue("model")
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Errorf("form file: %v", err)
			return
		}
		defer f.Close()
		gotFile, _ = io.ReadAll(f)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"hello voice"}`))
	}))
	t.Cleanup(srv.Close)

	client := NewASRClient(config.ASRConfig{BaseURL: srv.URL, Model: "whisper-1"})
	wav := []byte("RIFF-wav")
	text, err := client.Transcribe(context.Background(), wav)
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if text != "hello voice" {
		t.Fatalf("expected transcript 'hello voice', got %q", text)
	}
	if gotModel != "whisper-1" {
		t.Fatalf("expected model whisper-1, got %q", gotModel)
	}
	if string(gotFile) != "RIFF-wav" {
		t.Fatalf("expected uploaded WAV, got %q", string(gotFile))
	}
}

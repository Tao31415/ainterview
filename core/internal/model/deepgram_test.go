package model

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
)

func TestDeepgramTranscribe(t *testing.T) {
	wav := []byte("RIFF-test-wav")
	var gotModel, gotSmartFormat, gotAuth, gotContentType string
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/listen" {
			t.Errorf("path = %q", r.URL.Path)
		}
		gotModel = r.URL.Query().Get("model")
		gotSmartFormat = r.URL.Query().Get("smart_format")
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":{"channels":[{"alternatives":[{"transcript":"  hello world  "}]}]}}`))
	}))
	defer server.Close()

	client, err := NewDeepgramASR(config.ASRConfig{
		BaseURL: server.URL + "/v1",
		Model:   "nova-2",
		APIKey:  "sk-dg-test",
	})
	if err != nil {
		t.Fatalf("NewDeepgramASR: %v", err)
	}
	text, err := client.Transcribe(context.Background(), wav)
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if text != "hello world" {
		t.Fatalf("text = %q", text)
	}
	if gotModel != "nova-2" || gotSmartFormat != "true" {
		t.Fatalf("query: model=%q smart_format=%q", gotModel, gotSmartFormat)
	}
	if gotAuth != "Token sk-dg-test" || gotContentType != "audio/wav" {
		t.Fatalf("headers: auth=%q content-type=%q", gotAuth, gotContentType)
	}
	if string(gotBody) != string(wav) {
		t.Fatalf("body = %q, want %q", gotBody, wav)
	}
}

func TestDeepgramErrorsAndEmpty(t *testing.T) {
	t.Run("http error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "bad key", http.StatusUnauthorized)
		}))
		defer server.Close()
		client, err := NewDeepgramASR(config.ASRConfig{BaseURL: server.URL})
		if err != nil {
			t.Fatalf("NewDeepgramASR: %v", err)
		}
		_, err = client.Transcribe(context.Background(), []byte("x"))
		if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "bad key") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("empty result", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"results":{"channels":[]}}`))
		}))
		defer server.Close()
		client, err := NewDeepgramASR(config.ASRConfig{BaseURL: server.URL})
		if err != nil {
			t.Fatalf("NewDeepgramASR: %v", err)
		}
		text, err := client.Transcribe(context.Background(), []byte("x"))
		if err != nil || text != "" {
			t.Fatalf("text=%q err=%v", text, err)
		}
	})
}

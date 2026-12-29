package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

// Exercise the same HTTP endpoints and WebSocket as the browser. No model
// requests should leave the test server, even on an empty first launch.
func serveCore(t *testing.T, path string) string {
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
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	app := &coreApp{conversation: transport.NewConversation(session.NewSession(0), store), configPath: path}
	if err := app.rebuild(cfg); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.routes(store))
	t.Cleanup(srv.Close)
	return srv.URL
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

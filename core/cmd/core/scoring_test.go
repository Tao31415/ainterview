package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
)

type evaluation struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

func scoringService(t *testing.T, evaluate func(evaluation) string) string {
	t.Helper()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req evaluation
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) == 0 {
			http.Error(w, "bad request", 400)
			return
		}
		reply := "follow-up"
		if strings.Contains(req.Messages[0].Content, "evaluator") {
			reply = evaluate(req)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", reply)
	}))
	t.Cleanup(mock.Close)
	return mock.URL + "/v1"
}

func scoringConfig(url string, names ...string) config.Config {
	cfg := config.Config{LLM: config.LLMConfig{Model: "original", BaseURL: url}}
	for _, name := range names {
		cfg.Interview.Rubric = append(cfg.Interview.Rubric, interview.RubricDimension{Name: name, Criteria: "original criteria", Weight: 1})
	}
	return cfg
}

func finishPractice(t *testing.T, send func(string, any), read func(string) checkEvent, answer string) string {
	t.Helper()
	send("session.start", nil)
	id := read("session.status").Data.ID
	if answer != "" {
		send("chat.send", map[string]any{"text": answer, "text_only": true})
		read("chat.accepted")
		read("llm.delta")
		read("llm.done")
	}
	send("session.end", map[string]string{"session_id": id})
	if read("session.idle").Data.ID != id {
		t.Fatal("wrong idle session")
	}
	return id
}

func TestScoreValidation(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		rubric         []string
		valid          bool
	}{
		{"absent", `{}`, nil, false},
		{"null", `{"overall":null}`, nil, false},
		{"outside", `{"overall":120}`, nil, false},
		{"overflow", `{"overall":1e400}`, nil, false},
		{"fabricated", `{"overall":0,"dimensions":[{"name":"a","score":50}]}`, nil, false},
		{"missing score", `{"overall":50,"dimensions":[{"name":"a"}]}`, []string{"a"}, false},
		{"null score", `{"overall":50,"dimensions":[{"name":"a","score":null}]}`, []string{"a"}, false},
		{"negative", `{"overall":50,"dimensions":[{"name":"a","score":-1}]}`, []string{"a"}, false},
		{"wrong dimension", `{"overall":50,"dimensions":[{"name":"x","score":75}]}`, []string{"a"}, false},
		{"missing dimension", `{"overall":50}`, []string{"a"}, false},
		{"duplicates", `{"overall":50,"dimensions":[{"name":"a","score":70},{"name":"a","score":10}]}`, []string{"a", "b"}, false},
		{"zero", `{"overall":0}`, nil, true},
		{"limits", `{"overall":100,"dimensions":[{"name":"b","score":100},{"name":"a","score":0}]}`, []string{"a", "b"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := scoringService(t, func(evaluation) string { return tc.response })
			base := serveCore(t, t.TempDir()+"/config.yaml")
			request(t, "PUT", base+"/config", scoringConfig(service, tc.rubric...), 200)
			send, read, _ := connectCore(t, base)
			id := finishPractice(t, send, read, "answer")
			event := "error"
			if tc.valid {
				event = "score.result"
			}
			if read(event).Data.ID != id {
				t.Fatal("score attributed to the wrong session")
			}
			var detail sessionDetailResponse
			if err := json.Unmarshal(request(t, "GET", base+"/sessions/"+id, nil, 200), &detail); err != nil {
				t.Fatal(err)
			}
			if (detail.Score != nil) != tc.valid {
				t.Fatalf("unexpected persisted score: %+v", detail.Score)
			}
			if tc.name == "zero" && (detail.Score.Overall != 0 || len(detail.Score.Dimensions) != 0) {
				t.Fatal("zero score lost")
			}
			if tc.name == "limits" {
				scores := map[string]float64{}
				for _, d := range detail.Score.Dimensions {
					scores[d.Name] = d.Score
				}
				if detail.Score.Overall != 100 || len(scores) != 2 || scores["a"] != 0 || scores["b"] != 100 {
					t.Fatal("score bounds lost")
				}
			}
		})
	}
}

type scoreView struct {
	ID      string         `json:"session_id"`
	Status  string         `json:"score_status"`
	Attempt int            `json:"score_attempt"`
	Error   string         `json:"score_error"`
	Overall *float64       `json:"overall"`
	Score   *scoreResponse `json:"score"`
}

func checkScoreView(t *testing.T, base, id, status string) scoreView {
	t.Helper()
	var detail scoreView
	if err := json.Unmarshal(request(t, "GET", base+"/sessions/"+id, nil, 200), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Status != status || detail.ID != id || (status == "failed") != (detail.Error != "") {
		t.Fatalf("expected %s, got %+v", status, detail)
	}
	var list []scoreView
	if err := json.Unmarshal(request(t, "GET", base+"/sessions", nil, 200), &list); err != nil {
		t.Fatal(err)
	}
	for _, row := range list {
		if row.ID == id {
			if row.Status != detail.Status || row.Attempt != detail.Attempt || row.Error != detail.Error ||
				(row.Overall == nil) != (detail.Score == nil) || row.Overall != nil && *row.Overall != detail.Score.Overall {
				t.Fatalf("inconsistent summary %+v and detail %+v", row, detail)
			}
			return detail
		}
	}
	t.Fatal("session missing from list")
	return detail
}

func TestScoreSessionStatus(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	service := scoringService(t, func(req evaluation) string {
		calls.Add(1)
		select {
		case <-release:
		case <-t.Context().Done():
			return "{}"
		}
		if req.Messages[1].Content == "invalid" {
			return "{}"
		}
		return `{"overall":0}`
	})
	base := serveCore(t, t.TempDir()+"/config.yaml")
	request(t, "PUT", base+"/config", scoringConfig(service), 200)
	send, read, _ := connectCore(t, base)
	for _, answer := range []string{"", "   \t"} {
		id := finishPractice(t, send, read, answer)
		if d := checkScoreView(t, base, id, "skipped"); d.Score != nil || calls.Load() != 0 {
			t.Fatal("scored an empty answer")
		}
	}
	id := finishPractice(t, send, read, "valid")
	checkScoreView(t, base, id, "scoring")
	close(release)
	read("score.result")
	if d := checkScoreView(t, base, id, "success"); d.Score == nil || d.Score.Overall != 0 {
		t.Fatal("lost a real zero")
	}
	failed := finishPractice(t, send, read, "invalid")
	if e := read("error").Data; e.Kind != "scoring" || e.ID != failed {
		t.Fatal("unattributed scoring failure")
	}
	if d := checkScoreView(t, base, failed, "failed"); d.Score != nil || d.Attempt != 1 || calls.Load() != 2 {
		t.Fatal("invalid score accepted")
	}
}

func TestScoreRetryTargetsOriginalSession(t *testing.T) {
	var calls atomic.Int32
	first := make(chan struct{})
	releaseA, releaseRetry := make(chan struct{}), make(chan struct{})
	service := scoringService(t, func(req evaluation) string {
		n := calls.Add(1)
		if len(req.Messages) != 3 || req.Model != "original" || !strings.Contains(req.Messages[0].Content, "original criteria") {
			t.Error("changed model, rubric or transcript")
			return "{}"
		}
		if req.Messages[1].Content == "B" {
			return `{"overall":93,"dimensions":[{"name":"depth","score":93}]}`
		}
		if req.Messages[1].Content != "A" {
			t.Error("retried a different answer")
		}
		switch n {
		case 1:
			close(first)
			select {
			case <-releaseA:
			case <-t.Context().Done():
			}
			return "{}"
		case 3:
			select {
			case <-releaseRetry:
			case <-t.Context().Done():
			}
			return `{"overall":83,"dimensions":[{"name":"depth","score":82}]}`
		default:
			t.Error("unexpected evaluation")
			return "{}"
		}
	})
	base := serveCore(t, t.TempDir()+"/config.yaml")
	request(t, "PUT", base+"/config", scoringConfig(service, "depth"), 200)
	send, read, disconnect := connectCore(t, base)
	a := finishPractice(t, send, read, "A")
	select {
	case <-first:
	case <-time.After(3 * time.Second):
		t.Fatal("missing A evaluation")
	}
	b := finishPractice(t, send, read, "B")
	if read("score.result").Data.ID != b {
		t.Fatal("expected B result first")
	}
	checkScoreView(t, base, a, "scoring")
	close(releaseA)
	if e := read("error").Data; e.Kind != "scoring" || e.ID != a {
		t.Fatal("wrong failure target")
	}
	disconnect()
	cfg := scoringConfig(service, "other")
	cfg.LLM.Model = "updated"
	request(t, "PUT", base+"/config", cfg, 200)
	send, read, _ = connectCore(t, base, b)
	failed := checkScoreView(t, base, a, "failed")
	retry := map[string]any{"session_id": a, "score_attempt": failed.Attempt}
	for _, bad := range []any{nil, map[string]string{"session_id": "unknown"}, map[string]string{"session_id": b}} {
		send("score.retry", bad)
		if e := read("error").Data; e.Kind != "score_request" {
			t.Fatalf("unexpected rejection: %+v", e)
		}
	}
	send("score.retry", retry)
	if e := read("score.status").Data; e.ID != a || e.ScoreStatus != "scoring" || e.Attempt != 2 {
		t.Fatalf("wrong retry: %+v", e)
	}
	send("score.retry", retry)
	if read("error").Data.ID != a {
		t.Fatal("wrong duplicate target")
	}
	checkScoreView(t, base, a, "scoring")
	close(releaseRetry)
	if read("score.result").Data.ID != a {
		t.Fatal("retry switched sessions")
	}
	send("score.retry", retry)
	read("error")
	if view := checkScoreView(t, base, a, "success"); view.Attempt != 2 || view.Score.Overall != 83 {
		t.Fatal("wrong A score")
	}
	if view := checkScoreView(t, base, b, "success"); view.Attempt != 1 || view.Score.Overall != 93 || calls.Load() != 3 {
		t.Fatal("B changed or duplicate attempt")
	}
}

// The v1 rerun is still supported. A rejected result must not replace a
// previous valid score or any of its dimensions.
func TestScoreInvalidRerunPreservesPreviousResult(t *testing.T) {
	var n atomic.Int32
	service := scoringService(t, func(evaluation) string {
		if n.Add(1) == 1 {
			return `{"overall":90,"dimensions":[{"name":"depth","score":89}]}`
		}
		return `{"overall":120,"dimensions":[{"name":"depth","score":0}]}`
	})
	base := serveCore(t, t.TempDir()+"/config.yaml")
	request(t, "PUT", base+"/config", scoringConfig(service, "depth"), 200)
	send, read, _ := connectCore(t, base)
	id := finishPractice(t, send, read, "original")
	read("score.result")
	before := checkScoreView(t, base, id, "success")
	send("score.rerun", map[string]string{"session_id": "unknown"})
	read("error")
	send("score.rerun", nil)
	read("error")
	after := checkScoreView(t, base, id, "failed")
	if n.Load() != 2 || !reflect.DeepEqual(before.Score, after.Score) {
		t.Fatal("invalid result overwrote original score")
	}
}

func TestScoreRetryAfterWriteLock(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	service := scoringService(t, func(evaluation) string {
		calls.Add(1)
		select {
		case <-release:
		case <-t.Context().Done():
		}
		return `{"overall":84}`
	})
	dir := t.TempDir()
	base := serveCoreInDir(t, dir+"/config.yaml", dir)
	request(t, "PUT", base+"/config", scoringConfig(service), 200)
	send, read, _ := connectCore(t, base)
	id := finishPractice(t, send, read, "one answer")
	lock, err := sql.Open("sqlite", dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := lock.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	close(release)
	read("error")
	d := checkScoreView(t, base, id, "failed")
	if _, err := lock.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	send("score.retry", map[string]any{"session_id": id, "score_attempt": d.Attempt})
	read("score.status")
	read("score.result")
	if got := checkScoreView(t, base, id, "success"); got.Score.Overall != 84 || calls.Load() != 2 {
		t.Fatal("did not recover from lock")
	}
}

func TestScoreRepeatedCommandsAfterCompletion(t *testing.T) {
	var calls atomic.Int32
	service := scoringService(t, func(evaluation) string {
		n := calls.Add(1)
		if n == 2 {
			return `{"overall":null}`
		}
		return `{"overall":78}`
	})
	base := serveCore(t, t.TempDir()+"/config.yaml")
	request(t, "PUT", base+"/config", scoringConfig(service), 200)
	send, read, _ := connectCore(t, base)
	id := finishPractice(t, send, read, "answer")
	read("score.result")
	rerun := map[string]any{"session_id": id, "score_attempt": 1}
	send("score.rerun", rerun)
	read("score.status")
	read("error")
	send("score.rerun", rerun)
	if read("error").Data.Kind != "score_request" {
		t.Fatal("stale rerun accepted")
	}
	checkScoreView(t, base, id, "failed")
	send("score.retry", map[string]any{"session_id": id, "score_attempt": 2})
	read("score.status")
	read("score.result")
	send("score.rerun", rerun)
	if read("error").Data.Kind != "score_request" || calls.Load() != 3 {
		t.Fatal("stale command overwritten newer result")
	}
}

func TestScoreRetryAfterEndpointChange(t *testing.T) {
	var calls atomic.Int32
	original := scoringService(t, func(evaluation) string {
		if calls.Add(1) == 1 {
			return "{}"
		}
		return `{"overall":50}`
	})
	other := scoringService(t, func(evaluation) string {
		t.Error("original material sent to a different endpoint")
		return "{}"
	})
	base := serveCore(t, t.TempDir()+"/config.yaml")
	request(t, "PUT", base+"/config", scoringConfig(original), 200)
	send, read, disconnect := connectCore(t, base)
	id := finishPractice(t, send, read, "answer")
	read("error")
	disconnect()
	request(t, "PUT", base+"/config", scoringConfig(other), 200)
	send, read, disconnect = connectCore(t, base, id)
	old := map[string]any{"session_id": id, "score_attempt": 1}
	send("score.retry", old)
	if read("error").Data.ID != id {
		t.Fatal("missing endpoint failure")
	}
	send("score.retry", old)
	if read("error").Data.Kind != "score_request" {
		t.Fatal("replayed a failed retry")
	}
	if d := checkScoreView(t, base, id, "failed"); d.Attempt != 2 || d.Score != nil || calls.Load() != 1 {
		t.Fatal("wrong attempts after endpoint mismatch")
	}
	disconnect()
	request(t, "PUT", base+"/config", scoringConfig(original), 200)
	send, read, _ = connectCore(t, base, id)
	send("score.retry", map[string]any{"session_id": id, "score_attempt": 2})
	read("score.status")
	read("score.result")
	if d := checkScoreView(t, base, id, "success"); d.Attempt != 3 || calls.Load() != 2 {
		t.Fatal("restoring endpoint failed")
	}
}

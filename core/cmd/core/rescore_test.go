package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

type rerunPreview struct {
	Session string `json:"session_id"`
	Attempt int    `json:"score_attempt"`
	Version int64  `json:"review_version"`
	Model   string `json:"model"`
	Options []struct {
		Source       string `json:"source"`
		Name         string `json:"name"`
		Confirmation string `json:"confirmation"`
		Rubric       []struct {
			Name     string  `json:"name"`
			Criteria string  `json:"criteria"`
			Weight   float64 `json:"weight"`
		} `json:"rubric"`
	} `json:"options"`
}

func previewRerun(t *testing.T, base, id string) rerunPreview {
	t.Helper()
	path := base + "/sessions/" + id + "/rescore"
	resp, err := http.Get(path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("preview: HTTP %d, cache %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	var raw json.RawMessage
	var preview rerunPreview
	if json.NewDecoder(resp.Body).Decode(&raw) != nil || json.Unmarshal(raw, &preview) != nil || preview.Session != id || len(preview.Options) == 0 {
		t.Fatal("missing session-specific scoring options")
	}
	for _, field := range []string{"api_key", "127.0.0.1", "endpoint", "persona", "question_bank", "unrelated"} {
		if bytes.Contains(raw, []byte(field)) {
			t.Fatalf("unexpected %s in preview", field)
		}
	}
	return preview
}

func (p rerunPreview) command(t *testing.T, source string) map[string]any {
	t.Helper()
	for _, opt := range p.Options {
		if opt.Source == source && opt.Confirmation != "" {
			return map[string]any{"session_id": p.Session, "score_attempt": p.Attempt, "source": source, "confirmation": opt.Confirmation}
		}
	}
	t.Fatalf("missing scoring option %s", source)
	return nil
}

func rerunDetail(t *testing.T, base, id string) sessionDetailResponse {
	t.Helper()
	var d sessionDetailResponse
	if json.Unmarshal(request(t, "GET", base+"/sessions/"+id, nil, 200), &d) != nil || d.SessionID != id {
		t.Fatal("wrong session")
	}
	return d
}

func TestScoreRerunSelectedSession(t *testing.T) {
	calls := make(chan evaluation, 8)
	replies := make(chan string, 8)
	defer close(replies)
	url := scoringService(t, func(e evaluation) string {
		calls <- e
		select {
		case r := <-replies:
			return r
		case <-t.Context().Done():
			return "{}"
		}
	})
	receive := func() evaluation {
		t.Helper()
		select {
		case e := <-calls:
			return e
		case <-time.After(3 * time.Second):
			t.Fatal("no evaluation request")
			return evaluation{}
		}
	}
	dir := t.TempDir()
	base, stop := startCoreInDir(t, dir+"/config.yaml", dir)
	cfg := scoringConfig(url, "depth")
	request(t, "PUT", base+"/config", cfg, 200)
	update := func(method, id, standard string) string {
		t.Helper()
		status := 200
		if method == "POST" {
			status = 201
		}
		data := map[string]any{"name": "甲", "persona": "unrelated", "question_bank": []string{"unrelated"}, "rubric": []map[string]any{{"name": "clarity", "weight": 0.7, "criteria": standard}}}
		var p storage.PracticeConfig
		if json.Unmarshal(request(t, method, base+"/practice-configs"+id, data, status), &p) != nil || p.ID == "" {
			t.Fatal("practice not saved")
		}
		return p.ID
	}
	practice := update("POST", "", "first standard")
	send, read, closeSocket := connectCore(t, base)
	finish := func(answer string) string {
		t.Helper()
		id := finishPractice(t, send, read, answer)
		receive()
		replies <- `{"overall":71,"dimensions":[{"name":"depth","score":73}]}`
		read("score.result")
		return id
	}
	a, b := finish("only A"), finish("only B")
	oldA, oldB := rerunDetail(t, base, a), rerunDetail(t, base, b)
	reject := func(data any) {
		t.Helper()
		send("score.rerun", data)
		if e := read("error").Data; e.ID != a || e.Kind != "score_request" || e.Message == "" {
			t.Fatal("missing targeted rejection")
		}
	}
	first := previewRerun(t, base, a)
	update("PUT", "/"+practice, "revised standard")
	reject(first.command(t, practice))
	beforeReload := previewRerun(t, base, a)
	cfg.LLM.Model = "updated"
	request(t, "PUT", base+"/config", cfg, 200)
	reject(beforeReload.command(t, practice))
	p := previewRerun(t, base, a)
	if p.Model != "updated" || p.Attempt != 1 || p.Version != oldA.Review.Version || len(p.Options) != 1 || p.Options[0].Name != "甲" || len(p.Options[0].Rubric) != 1 || p.Options[0].Rubric[0].Criteria != "revised standard" || p.Options[0].Rubric[0].Weight != 0.7 {
		t.Fatal("preview does not reflect saved conditions")
	}
	for _, key := range []string{"source", "confirmation", "score_attempt"} {
		bad := p.command(t, practice)
		delete(bad, key)
		reject(bad)
	}
	wrong := previewRerun(t, base, b).command(t, practice)
	wrong["session_id"] = a
	reject(wrong)
	if len(calls) != 0 || !reflect.DeepEqual(oldA, rerunDetail(t, base, a)) {
		t.Fatal("preview or stale request advanced the job")
	}
	cmd := p.command(t, practice)
	send("score.rerun", cmd)
	if e := read("score.status").Data; e.ID != a || e.Attempt != 2 {
		t.Fatal("wrong target")
	}
	got := receive()
	if got.Model != "updated" || !strings.Contains(got.Messages[0].Content, "clarity (weight 0.7): revised standard") || len(got.Messages) != 3 || got.Messages[1].Content != "only A" {
		t.Fatal("wrong scoring input")
	}
	reject(cmd)
	request(t, "GET", base+"/sessions/"+a+"/rescore", nil, 409)
	closeSocket()
	update("PUT", "/"+practice, "later standard")
	cfg.LLM.Model = "later"
	request(t, "PUT", base+"/config", cfg, 200)
	send, read, closeSocket = connectCore(t, base, b)
	replies <- `{"overall":92,"dimensions":[{"name":"clarity","score":91}]}`
	if e := read("score.result").Data; e.ID != a {
		t.Fatal("wrong completion after reconnect")
	}
	reject(cmd)
	success := rerunDetail(t, base, a)
	if len(success.Reports) != 2 || !reflect.DeepEqual(success.Reports[1], oldA.Reports[0]) || success.Score.Overall != 92 || !reflect.DeepEqual(oldA.PracticeConfig, success.PracticeConfig) {
		t.Fatal("wrong version or opening")
	}
	saved := reportList(t, request(t, "GET", base+"/sessions/"+a, nil, 200), a, 2)[0]
	if *saved.Model != "updated" || *saved.Dimensions[0].Criteria != "revised standard" || *saved.Dimensions[0].Weight != 0.7 {
		t.Fatal("saved conditions drifted")
	}
	// Revise a saved assignment after submission. A retry must keep the
	// previous answer even if it is no longer eligible for a new run.
	next := previewRerun(t, base, a).command(t, practice)
	send("score.rerun", next)
	read("score.status")
	failed := receive()
	editEvidenceReview(t, base+"/sessions/"+a, map[string]any{"action": "ignore", "message_id": oldA.Review.Answers[0].MessageID, "version": oldA.Review.Version})
	read("review.changed")
	replies <- `{"overall":110}`
	read("error")
	send("score.rerun", next)
	if e := read("error").Data; e.ID != a || e.Kind != "no_answers" {
		t.Fatal("all ignored answers accepted")
	}
	if d := checkScoreView(t, base, a, "failed"); d.Attempt != 3 || d.Score.Overall != 92 {
		t.Fatal("failed attempt replaced latest success")
	}
	if !reflect.DeepEqual(success.Reports, rerunDetail(t, base, a).Reports) {
		t.Fatal("failed attempt wrote a report")
	}
	request(t, "GET", base+"/sessions/"+a+"/rescore", nil, 422)
	closeSocket()
	stop()
	base = serveCoreInDir(t, dir+"/config.yaml", dir)
	cfg.LLM.Model = "changed again"
	request(t, "PUT", base+"/config", cfg, 200)
	update("PUT", "/"+practice, "third standard")
	send, read, _ = connectCore(t, base, b)
	send("score.retry", map[string]any{"session_id": a, "score_attempt": 3})
	read("score.status")
	if retry := receive(); !reflect.DeepEqual(retry, failed) {
		t.Fatal("retry scope/model/criteria changed")
	}
	replies <- `{"overall":94,"dimensions":[{"name":"clarity","score":93}]}`
	read("score.result")
	restored := rerunDetail(t, base, a)
	if len(restored.Reports) != 3 || restored.Score.Overall != 94 || !reflect.DeepEqual(restored.Reports[1:], success.Reports) || !reflect.DeepEqual(oldB, rerunDetail(t, base, b)) || len(calls) != 0 {
		t.Fatal("retry modified earlier reports or B")
	}
}

func TestScoreRerunRejectedTargets(t *testing.T) {
	var calls atomic.Int32
	url := scoringService(t, func(e evaluation) string {
		calls.Add(1)
		return `{"overall":81}`
	})
	base := serveCore(t, t.TempDir()+"/config.yaml")
	request(t, "PUT", base+"/config", scoringConfig(url), 200)
	send, read, _ := connectCore(t, base)
	empty := finishPractice(t, send, read, "  ")
	gone := finishPractice(t, send, read, "gone")
	read("score.result")
	deleteSelection(t, base, gone, "session", 200)
	read("session.deleted")
	b := finishPractice(t, send, read, "keep B")
	read("score.result")
	before := rerunDetail(t, base, b)
	send("session.start", nil)
	active := read("session.status").Data.ID
	for _, target := range []struct {
		id     string
		status int
		kind   string
	}{
		{"unknown", 404, "score_request"}, {gone, 404, "score_request"}, {active, 409, "score_request"}, {empty, 422, "no_answers"},
	} {
		request(t, "GET", base+"/sessions/"+target.id+"/rescore", nil, target.status)
		send("score.rerun", map[string]any{"session_id": target.id, "score_attempt": 0})
		if e := read("error").Data; e.Kind != target.kind || e.ID != target.id || e.Message == "" {
			t.Fatalf("incorrect rejection for %s: %s", target.id, e.Message)
		}
	}
	for _, bad := range []any{"", map[string]any{}, map[string]any{"session_id": b}, map[string]any{"session_id": b, "score_attempt": nil}, map[string]any{"session_id": b, "score_attempt": -1}, map[string]any{"session_id": b, "score_attempt": 1.5}} {
		send("score.rerun", bad)
		if read("error").Data.Kind != "score_request" {
			t.Fatal("invalid selection accepted")
		}
	}
	if calls.Load() != 2 || !reflect.DeepEqual(before, rerunDetail(t, base, b)) {
		t.Fatal("rejected target affected B")
	}
}

// An imported transcript can predate the job table and the practice snapshot.
// A stale command must not create a job, even when INSERT has no conflict.
func TestScoreRerunLegacyReviewAndFirstAttempt(t *testing.T) {
	dir, store := exportFixture(t)
	id, err := store.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	for _, answer := range []string{"excluded", "keep"} {
		if err := store.SaveMessage("user", answer); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.EndSession(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	service := scoringService(t, func(e evaluation) string {
		calls.Add(1)
		if len(e.Messages) != 2 || e.Messages[1].Content != "keep" {
			t.Error("incorrect saved scope")
		}
		return `{"overall":0}`
	})
	cfg := scoringConfig(service)
	cfg.VAD, cfg.TTS = config.Default().VAD, config.Default().TTS
	base, stop := contextCore(t, dir, &cfg)
	send, read, disconnect := connectCore(t, base, id)
	initial := previewRerun(t, base, id)
	if initial.Attempt != 0 || len(initial.Options) != 1 || initial.Options[0].Rubric == nil || len(initial.Options[0].Rubric) != 0 {
		t.Fatal("invented conditions for imported session")
	}
	stale := initial.command(t, "default")
	wrongAttempt := map[string]any{"session_id": id, "score_attempt": 2}
	send("score.rerun", wrongAttempt)
	read("error")
	before := rerunDetail(t, base, id)
	editEvidenceReview(t, base+"/sessions/"+id, map[string]any{"action": "ignore", "version": initial.Version, "message_id": before.Review.Answers[0].MessageID})
	read("review.changed")
	send("score.rerun", stale)
	if e := read("error").Data; e.ID != id || e.Kind != "score_request" {
		t.Fatal("stale review accepted")
	}
	fresh := previewRerun(t, base, id)
	if fresh.Version == initial.Version || fresh.Attempt != 0 || calls.Load() != 0 {
		t.Fatal("stale request consumed an attempt")
	}
	cmd := fresh.command(t, "default")
	send("score.rerun", cmd)
	read("score.status")
	read("score.result")
	disconnect()
	stop()
	base, _ = contextCore(t, dir, &cfg)
	send, read, _ = connectCore(t, base, id)
	send("score.rerun", cmd)
	read("error")
	d := rerunDetail(t, base, id)
	if d.PracticeConfig != nil || d.Attempt != 1 || len(d.Reports) != 1 || d.Score.Overall != 0 || calls.Load() != 1 {
		t.Fatal("legacy first attempt duplicated or changed snapshot")
	}
	// Deleting the session invalidates even an otherwise fresh confirmation.
	next := previewRerun(t, base, id).command(t, "default")
	deleteSelection(t, base, id, "session", 200)
	read("session.deleted")
	send("score.rerun", next)
	if e := read("error").Data; e.ID != id || e.Kind != "score_request" || calls.Load() != 1 {
		t.Fatal("deleted target accepted")
	}
	request(t, "GET", base+"/sessions/"+id, nil, 404)
}

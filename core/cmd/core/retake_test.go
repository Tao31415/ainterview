package main

import (
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

const selectedFollowup = "技术选型时，为什么选 SQLite？"

// Seed the immutable report through the existing store, then exercise the
// real socket and HTTP endpoints, including the actual evaluator request.
func retakeFixture(t *testing.T) (string, string, map[string]any) {
	t.Helper()
	dir, store := exportFixture(t)
	id, err := store.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct{ kind, text, answer string }{
		{"question", "项目背景？", "原项目介绍"},
		{"followup", selectedFollowup, "原回答"},
	} {
		if _, err = store.SaveTurn(id, storage.Turn{Role: "assistant", Text: q.text, Source: "interviewer", Spans: []interview.Span{{Kind: q.kind, End: len([]rune(q.text))}}}, 0); err != nil {
			t.Fatal(err)
		}
		if _, err = store.SaveTurn(id, storage.Turn{Role: "user", Text: q.answer, Source: "text"}, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err = store.EndSession(); err != nil {
		t.Fatal(err)
	}
	review, err := store.Review(id)
	if err != nil {
		t.Fatal(err)
	}
	var questions []storage.QuestionResult
	for _, q := range review.Questions {
		questions = append(questions, storage.QuestionResult{ScoringQuestion: storage.ScoringQuestion{ID: q.ID, Text: q.Text, Kind: q.Kind, State: "answered"}})
	}
	weight := 0.0
	for i, standard := range []string{"说明取舍", "新版标准", "缺失权重", "缺失分数", "旧报告", "待确认", "", "错误题面", "无维度"} {
		basis := storage.ReportBasis{Model: "old", Rubric: []storage.ReportCriterion{{Name: "depth", Criteria: standard, Weight: &weight}}, Feedback: &storage.QuestionFeedback{Questions: questions}}
		dims := []storage.DimensionScore{{Name: "depth", Score: 70}}
		switch i + 1 {
		case 3:
			basis.Rubric[0].Weight = nil
		case 4:
			dims = nil
		case 5:
			basis.Feedback = nil
		case 8:
			basis.Feedback.Questions = append([]storage.QuestionResult(nil), questions...)
			basis.Feedback.Questions[1].Text = "实际未问过的题目"
		case 9:
			basis.Rubric = nil
			dims = nil
		case 6:
			basis.Feedback.Questions = append([]storage.QuestionResult(nil), questions...)
			basis.Feedback.Questions[1].State = "pending_question"
		}
		if err = store.SaveScore(storage.Score{SessionID: id, Overall: 90, Dimensions: dims, Basis: basis}); err != nil {
			t.Fatal(err)
		}
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	return dir, id, map[string]any{
		"session_id": id, "report_version": 1, "question_id": questions[1].ID,
		"request_id": "ca03db52-dd49-4d91-98a9-841b6d617732", "opening_mode": "text",
	}
}

func retakeEvaluation(e evaluation) string {
	_, raw, _ := strings.Cut(e.Messages[0].Content, "## Question index\n")
	var index struct {
		ID        string                    `json:"session_id"`
		Questions []storage.ScoringQuestion `json:"questions"`
	}
	if json.Unmarshal([]byte(raw), &index) != nil || len(index.Questions) != 1 || index.Questions[0].Text != selectedFollowup {
		return "{}"
	}
	result, _ := json.Marshal(map[string]any{
		"overall": 82, "dimensions": []map[string]any{{"name": "depth", "score": 82}},
		"evaluations": []map[string]any{{
			"session_id": index.ID, "question_id": index.Questions[0].ID,
			"name": "depth", "status": "insufficient_evidence", "reason": "需要实例",
		}},
	})
	return string(result)
}

func TestRetakeSelectedReport(t *testing.T) {
	dir, original, cmd := retakeFixture(t)
	received := make(chan evaluation, 2)
	url := scoringService(t, func(e evaluation) string {
		received <- e
		return retakeEvaluation(e)
	})
	cfg := scoringConfig(url, "unrelated")
	cfg.VAD, cfg.TTS = config.Default().VAD, config.Default().TTS
	cfg.Interview.QuestionBank = []string{"当前题库"}
	base, stop := contextCore(t, dir, &cfg)
	send, read, disconnect := connectCore(t, base, original)
	old := rerunDetail(t, base, original)
	send("session.retake", cmd)
	start := read("session.status").Data
	if start.Status != "active" || start.ID == "" || start.ID == original ||
		start.Opening == nil || start.Opening.Question != selectedFollowup || start.Opening.Text != "ready" || start.Opening.Audio != "skipped" ||
		start.Retake == nil || start.Retake.ID != original || start.Retake.Version != 1 || start.Retake.Question != cmd["question_id"] {
		t.Fatal("missing selected question or report reference")
	}
	for _, text := range []string{"新回答", "第二段"} {
		send("chat.send", map[string]any{"text": text, "text_only": true})
		if read("chat.accepted").Data.Text != text {
			t.Fatal("lost new answer")
		}
	}
	send("session.end", map[string]string{"session_id": start.ID})
	read("session.idle")
	read("score.result")
	e := <-received
	if len(e.Messages) != 4 || e.Messages[1].Content != selectedFollowup || e.Messages[2].Content != "新回答" || e.Messages[3].Content != "第二段" ||
		!strings.Contains(e.Messages[0].Content, "depth (weight 0): 说明取舍") {
		t.Fatal("wrong scoring material or conditions")
	}
	disconnect()
	stop()
	base, _ = contextCore(t, dir, &cfg)
	got := rerunDetail(t, base, start.ID)
	if !reflect.DeepEqual(rerunDetail(t, base, original), old) || len(got.Reports) != 1 ||
		got.Reports[0].Overall != 82 || len(got.Review.Questions) != 1 || got.Review.Questions[0].Kind != "followup" ||
		got.Review.Questions[0].ID == cmd["question_id"] || len(got.Review.Answers) != 2 || len(got.Messages) != 3 {
		t.Fatal("not an independent, durable session")
	}
	var detail struct {
		Retake *testRetakeSource `json:"retake"`
	}
	if json.Unmarshal(request(t, "GET", base+"/sessions/"+start.ID, nil, 200), &detail) != nil || !reflect.DeepEqual(detail.Retake, start.Retake) {
		t.Fatal("source changed after restart")
	}
}

type testRetakeSource struct {
	ID       string `json:"session_id"`
	Version  int    `json:"report_version"`
	Question string `json:"question_id"`
}

func TestRetakeInvalidSelection(t *testing.T) {
	dir, id, cmd := retakeFixture(t)
	cfg := config.Default()
	cfg.Interview.Rubric = []interview.RubricDimension{{Name: "current", Criteria: "unrelated"}}
	base, _ := contextCore(t, dir, cfg)
	send, read, _ := connectCore(t, base, id)
	before := rerunDetail(t, base, id)
	for _, tc := range []struct {
		field  string
		value  any
		reason string
	}{
		{"session_id", "absent", "报告版本"},
		{"report_version", 0, "选择"},
		{"report_version", 1.5, "选择"},
		{"report_version", 10, "报告版本"},
		{"report_version", 8, "题面"},
		{"report_version", 9, "维度"},
		{"question_id", "other", "题面"},
		{"report_version", 3, "维度"},
		{"report_version", 5, "题面"},
		{"report_version", 6, "题面"},
		{"report_version", 7, "标准"},
		{"opening_mode", "auto", "选择"},
		{"request_id", "", "选择"},
		{"rubric", "foreign", "选择"},
		{"report_version", 4, "维度"},
	} {
		bad := maps.Clone(cmd)
		bad[tc.field] = tc.value
		send("session.retake", bad)
		if ev := read("error").Data; ev.Kind != "retake" || !strings.Contains(ev.Message, tc.reason) {
			t.Fatalf("wrong rejection for %s %v: %s", tc.field, tc.value, ev.Message)
		}
	}
	if !reflect.DeepEqual(before, rerunDetail(t, base, id)) {
		t.Fatal("invalid start changed source")
	}
	deleteSelection(t, base, id, "session", 200)
	read("session.deleted")
	send("session.retake", cmd)
	if ev := read("error").Data; ev.Kind != "retake" || !strings.Contains(ev.Message, "找不到") {
		t.Fatal("deleted source accepted")
	}
}

func TestRetakeRepeatedStart(t *testing.T) {
	dir, source, cmd := retakeFixture(t)
	cfg := config.Default()
	base, stop := contextCore(t, dir, cfg)
	send, read, disconnect := connectCore(t, base, source)
	second, observe, closeObserver := connectCore(t, base, source)
	send("session.retake", cmd)
	id := read("session.status").Data.ID
	if observe("session.status").Data.ID != id {
		t.Fatal("wrong observer session")
	}
	second("session.retake", cmd)
	if e := observe("error").Data; e.Kind != "retake" || !strings.Contains(e.Message, "进行中") {
		t.Fatal("retake took control from another page")
	}
	closeObserver()
	send("session.retake", cmd)
	read("error")
	send("session.start", nil)
	if read("session.status").Data.ID != id {
		t.Fatal("regular start replaced retake")
	}
	send("session.end", map[string]string{"session_id": id})
	if ev := read("session.idle").Data; ev.ID != id || ev.ScoreStatus != "skipped" {
		t.Fatal("retake without an answer should not score")
	}
	disconnect()
	stop()
	base, _ = contextCore(t, dir, cfg)
	send, read, _ = connectCore(t, base, id)
	send("session.retake", cmd)
	if ev := read("error").Data; ev.Kind != "retake" || !strings.Contains(ev.Message, "已处理") {
		t.Fatalf("replay was not identified: %s", ev.Message)
	}
	if len(rerunDetail(t, base, id).Messages) != 1 {
		t.Fatal("opening repeated")
	}
	cmd["request_id"] = "d2366240-f09a-4340-b504-b94269d184e4"
	cmd["question_id"] = rerunDetail(t, base, source).Reports[0].Feedback.Questions[0].ID
	send("session.retake", cmd)
	next := read("session.status").Data
	if next.ID == id || next.Opening.Question != "项目背景？" {
		t.Fatal("new selection failed")
	}
	deleteSelection(t, base, source, "session", 200)
	read("session.deleted")
	send("session.end", map[string]string{"session_id": next.ID})
	read("session.idle")
	for _, created := range []string{next.ID, id} {
		got := rerunDetail(t, base, created)
		if got.Retake != nil || len(got.Messages) != 1 || len(got.Review.Questions) != 1 {
			t.Fatal("source deletion left a reference or removed the independent opening")
		}
	}
}

// A has two retakes, B and C. D was started from B's own report. Removing
// A must detach both direct retakes without invalidating D's link to B.
func TestRetakeDeletionOnlyUnlinksDirectSources(t *testing.T) {
	dir, a, cmd := retakeFixture(t)
	cfg := scoringConfig(scoringService(t, retakeEvaluation), "depth")
	cfg.VAD, cfg.TTS = config.Default().VAD, config.Default().TTS
	base, stop := contextCore(t, dir, &cfg)
	send, read, disconnect := connectCore(t, base, a)
	retake := func(parent, question, answer string) string {
		t.Helper()
		send("session.retake", map[string]any{
			"session_id": parent, "question_id": question, "report_version": 1,
			"opening_mode": "text", "request_id": "retake-deletion-" + answer,
		})
		start := read("session.status").Data
		if start.Retake == nil || start.Retake.ID != parent || start.Opening == nil || start.Opening.Question != selectedFollowup {
			t.Fatal("retake did not use the selected follow-up")
		}
		send("chat.send", map[string]any{"text": answer, "text_only": true})
		read("chat.accepted")
		send("session.end", map[string]string{"session_id": start.ID})
		read("session.idle")
		if read("score.result").Data.ID != start.ID {
			t.Fatal("report saved for another session")
		}
		return start.ID
	}
	b := retake(a, cmd["question_id"].(string), "child-b")
	c := retake(a, cmd["question_id"].(string), "child-c")
	d := retake(b, rerunDetail(t, base, b).Review.Questions[0].ID, "grandchild-d")
	compare := func(id, parent string) string { return base + "/sessions/" + id + "/comparison/" + parent }
	for _, id := range []string{b, c} {
		deletionRequest(t, compare(id, a), "PUT", `{"source_version":2,"retake_version":1}`, 200)
	}
	pair := request(t, "GET", compare(d, b), nil, 200)
	before := make(map[string]sessionDetailResponse)
	for _, id := range []string{b, c, d} {
		detail := rerunDetail(t, base, id)
		if id != d {
			detail.Retake = nil
		}
		before[id] = detail
	}
	archive := readExport(t, base+"/sessions/"+b+"/export")
	deleteSelection(t, base, a, "session", 200)
	if read("session.deleted").Data.ID != a {
		t.Fatal("wrong deletion target")
	}
	check := func() {
		t.Helper()
		for id, want := range before {
			if !reflect.DeepEqual(rerunDetail(t, base, id), want) {
				t.Fatalf("unexpected change to %s", id)
			}
		}
		for _, id := range []string{b, c} {
			request(t, "GET", compare(id, a), nil, 404)
			deletionRequest(t, compare(id, a), "PUT", `{"source_version":1,"retake_version":1}`, 404)
		}
		if !reflect.DeepEqual(request(t, "GET", compare(d, b), nil, 200), pair) || !reflect.DeepEqual(readExport(t, base+"/sessions/"+b+"/export"), archive) {
			t.Fatal("source deletion changed a surviving comparison or export")
		}
	}
	check()
	disconnect()
	stop()
	base, _ = contextCore(t, dir, &cfg)
	check()
}

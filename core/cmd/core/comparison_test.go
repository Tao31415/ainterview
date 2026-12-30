package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Build persisted reports through the public Store API. Keep the overall and
// session dimension scores different from either question score.
func TestCompareRetake(t *testing.T) {
	dir, s := exportFixture(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	original, err := s.StartSession()
	check(err)
	add := func(id, role, text string) int64 {
		t.Helper()
		turn := storage.Turn{Role: role, Text: text, Source: "text"}
		if role == "assistant" {
			turn.Source = "interviewer"
			turn.Spans = []interview.Span{{Kind: "followup", End: len([]rune(text))}}
		}
		mid, err := s.SaveTurn(id, turn, 0)
		check(err)
		return mid
	}
	// Identical wording does not identify the same occurrence.
	add(original, "assistant", selectedFollowup)
	other := add(original, "user", "无关回答，断网可用。")
	add(original, "assistant", selectedFollowup)
	old := add(original, "user", "原回答，断网可用。")
	check(s.EndSession())
	review, err := s.Review(original)
	check(err)
	asked := review.Questions[1]
	type change func(*storage.Score)
	save := func(id string, q storage.Question, mid int64, value float64, edit change) {
		t.Helper()
		zero := 0.0
		sc := storage.Score{SessionID: id, Overall: 90, Dimensions: []storage.DimensionScore{{Name: "取舍", Score: 94}},
			Basis: storage.ReportBasis{Model: "local", AnswerMessageIDs: []int64{mid},
				Rubric: []storage.ReportCriterion{{Name: "取舍", Weight: &zero, Criteria: "说明取舍"}},
				Feedback: &storage.QuestionFeedback{Questions: []storage.QuestionResult{{
					ScoringQuestion: storage.ScoringQuestion{ID: q.ID, Text: q.Text, Kind: q.Kind, State: "answered", AnswerIDs: []int64{mid}},
					Dimensions:      []storage.DimensionFeedback{{Name: "取舍", Status: "scored", Score: &value, MessageID: mid, Quote: "断网可用", Reason: "提到离线", Suggestion: "说明同步成本"}},
				}}},
			},
		}
		if edit != nil {
			edit(&sc)
		}
		check(s.SaveScore(sc))
	}
	save(original, asked, old, 70, nil)
	child, err := s.StartRetake(storage.RetakeRequest{RetakeSource: storage.RetakeSource{SessionID: original, QuestionID: asked.ID, ReportVersion: 1}, RequestID: "first-comparison"}, "text", "whole")
	check(err)
	next := add(child, "user", "新回答，断网可用。")
	check(s.EndSession())
	current, err := s.Review(child)
	check(err)
	save(child, current.Questions[0], next, 82, nil)
	save(original, asked, old, 78, nil)
	save(child, current.Questions[0], next, 0, nil)
	save(original, asked, old, 0, nil)
	cases := []struct {
		reason string
		edit   change
	}{
		{"模型不同", func(s *storage.Score) { s.Basis.Model = "different" }},
		{"模型未知", func(s *storage.Score) { s.Basis.Model = " " }},
		{"维度不同", func(s *storage.Score) {
			s.Basis.Rubric[0].Name = "表达"
			s.Dimensions[0].Name = "表达"
			s.Basis.Feedback.Questions[0].Dimensions[0].Name = "表达"
		}},
		{"维度", func(s *storage.Score) { s.Basis.Rubric = nil }},
		{"权重不同", func(s *storage.Score) { w := 0.1; s.Basis.Rubric[0].Weight = &w }},
		{"权重未知", func(s *storage.Score) { s.Basis.Rubric[0].Weight = nil }},
		{"标准不同", func(s *storage.Score) { s.Basis.Rubric[0].Criteria = "量化取舍" }},
		{"标准未知", func(s *storage.Score) { s.Basis.Rubric[0].Criteria = "" }},
		{"依据", func(s *storage.Score) { s.Basis.Feedback.Questions[0].Dimensions = nil }},
		{"证据不足", func(s *storage.Score) {
			s.Basis.Feedback.Questions[0].Dimensions[0] = storage.DimensionFeedback{Name: "取舍", Status: "insufficient_evidence", Reason: "内容太少"}
		}},
		{"依据", func(s *storage.Score) { s.Basis.Feedback.Questions[0].Dimensions[0].Quote = "虚构" }},
		{"依据", func(s *storage.Score) {
			s.Basis.Feedback.Questions[0].Dimensions[0].MessageID = other
			s.Basis.AnswerMessageIDs = []int64{old, other}
		}},
		{"依据", func(s *storage.Score) { s.Basis.AnswerMessageIDs = nil }},
		{"依据", func(s *storage.Score) { s.Basis.Feedback.Questions[0].Dimensions[0].Score = nil }},
		{"题目", func(s *storage.Score) { s.Basis.Feedback.Questions[0].ID = review.Questions[0].ID }},
		{"题面", func(s *storage.Score) { s.Basis.Feedback.Questions[0].Text = "改写后" }},
		{"逐题", func(s *storage.Score) { s.Basis.Feedback = nil }},
		{"依据", func(s *storage.Score) { s.Basis.Feedback.Questions[0].Dimensions[0].Quote = "，" }},
		{"依据", func(s *storage.Score) { s.Basis.Feedback.Questions[0].Dimensions[0].Suggestion = " " }},
		{"依据", func(s *storage.Score) { *s.Basis.Feedback.Questions[0].Dimensions[0].Score = 101 }},
		{"依据冲突", func(s *storage.Score) {
			q := s.Basis.Feedback.Questions[0]
			q.ID = review.Questions[0].ID
			s.Basis.Feedback.Questions = append(s.Basis.Feedback.Questions, q)
		}},
		{"归属待确认", func(s *storage.Score) { s.Basis.Feedback.Questions[0].State = "pending_answer" }},
		{"不适用", func(s *storage.Score) {
			s.Basis.Feedback.Questions[0].Dimensions[0] = storage.DimensionFeedback{Name: "取舍", Status: "not_applicable", Reason: "不适用"}
		}},
		{"维度", func(s *storage.Score) { s.Dimensions = nil }},
		{"维度", func(s *storage.Score) { s.Basis.Rubric = append(s.Basis.Rubric, s.Basis.Rubric[0]) }},
	}
	for _, tc := range cases {
		save(original, asked, old, 60, tc.edit)
	}
	// Order is immaterial. A difference in a second criterion affects both.
	bindSecond := func(score *storage.Score) {
		d := score.Basis.Feedback.Questions[0].Dimensions[0]
		d.Name = "完整性"
		score.Basis.Feedback.Questions[0].Dimensions = append(score.Basis.Feedback.Questions[0].Dimensions, d)
		score.Dimensions = append(score.Dimensions, storage.DimensionScore{Name: d.Name, Score: 98})
		score.Basis.Rubric = append(score.Basis.Rubric, storage.ReportCriterion{Name: d.Name, Weight: new(1.0), Criteria: "边界"})
	}
	save(original, asked, old, 70, bindSecond)
	save(child, current.Questions[0], next, 82, func(sc *storage.Score) {
		bindSecond(sc)
		sc.Basis.Rubric[0], sc.Basis.Rubric[1] = sc.Basis.Rubric[1], sc.Basis.Rubric[0]
	})
	save(child, current.Questions[0], next, 82, func(sc *storage.Score) {
		bindSecond(sc)
		sc.Basis.Rubric[1].Criteria = "不同"
	})
	save(child, current.Questions[0], next, 82, func(sc *storage.Score) {
		bindSecond(sc)
		sc.Basis.Feedback.Questions[0].Dimensions[1] = storage.DimensionFeedback{Name: "完整性", Status: "insufficient_evidence", Reason: "缺失"}
	})
	check(s.Close())
	base, stop := contextCore(t, dir, config.Default())
	path := "/sessions/" + child + "/comparison/" + original
	get := func() []byte { return request(t, "GET", base+path, nil, 200) }
	put := func(a, b, status int) []byte {
		return deletionRequest(t, base+path, "PUT", fmt.Sprintf(`{"source_version":%d,"retake_version":%d}`, a, b), status)
	}
	expect := func(raw []byte, a, b int, delta float64) {
		t.Helper()
		type side struct {
			Version int
			ID      string `json:"session_id"`
		}
		var body struct {
			Source, Retake side
			Dimensions     []struct {
				Name  string
				Delta *float64
			}
		}
		check(json.Unmarshal(raw, &body))
		if body.Source != (side{a, original}) || body.Retake != (side{b, child}) || len(body.Dimensions) != 1 || body.Dimensions[0].Name != "取舍" || body.Dimensions[0].Delta == nil || *body.Dimensions[0].Delta != delta {
			t.Fatalf("wrong versions or delta: %s", raw)
		}
		for _, v := range []string{"无关回答", "overall", "private-marker"} {
			if bytes.Contains(raw, []byte(v)) {
				t.Fatalf("included %s", v)
			}
		}
		for _, v := range []string{"原回答", "新回答", "说明同步成本", "断网可用"} {
			if !bytes.Contains(raw, []byte(v)) {
				t.Fatalf("missing %s", v)
			}
		}
	}
	before := rerunDetail(t, base, child)
	expect(get(), 1, 1, 12)
	for i, tc := range cases {
		raw := string(put(i+4, 1, 200))
		if strings.Contains(raw, `"delta"`) || !strings.Contains(raw, tc.reason) || !strings.Contains(raw, "新回答") || strings.Contains(raw, "无关回答") {
			t.Errorf("%d: want %s without delta: %s", i, tc.reason, raw)
		}
	}
	multi := len(cases) + 4
	for version, count := range map[int]int{3: 2, 4: 0, 5: 1} {
		raw := put(multi, version, 200)
		if bytes.Count(raw, []byte(`"delta":12`)) != count || bytes.Count(raw, []byte(`"delta"`)) != count {
			t.Errorf("incorrect multi-dimension comparison %s", raw)
		}
	}
	expect(put(3, 2, 200), 3, 2, 0)
	expect(put(1, 2, 200), 1, 2, -70)
	expect(put(2, 1, 200), 2, 1, 4)
	for _, bad := range []string{`{}`, `{"source_version":1,"source_version":2,"retake_version":1}`, `{"source_version":1,"retake_version":1} {}`, `{"source_version":1.5,"retake_version":1}`} {
		deletionRequest(t, base+path, "PUT", bad, 400)
	}
	put(0, 1, 400)
	put(1, 999, 404)
	deletionRequest(t, base+path, "PUT", `{"source_version":1,"retake_version":1,"overall":10}`, 400)
	request(t, "GET", base+"/sessions/"+original+"/comparison/"+child, nil, 404)
	request(t, "GET", base+path+"x", nil, 404)
	stop()
	base, _ = contextCore(t, dir, config.Default())
	expect(get(), 2, 1, 4)
	if !reflect.DeepEqual(before, rerunDetail(t, base, child)) {
		t.Fatal("comparison changed the retake origin or report")
	}
	deleteSelection(t, base, original, "audio", 200)
	expect(get(), 2, 1, 4)
	deleteSelection(t, base, original, "session", 200)
	request(t, "GET", base+path, nil, 404)
	put(1, 1, 404)
}

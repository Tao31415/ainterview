package analysis

import (
	"slices"
	"strings"

	"github.com/Tao31415/ainterview/core/internal/storage"
)

// A comparison deliberately has no session-level scores. Only a verified
// per-question evaluation can contribute to a difference.
type Comparison struct {
	Source        ComparisonSide      `json:"source"`
	Retake        ComparisonSide      `json:"retake"`
	OriginVersion int                 `json:"origin_version"`
	Issues        []string            `json:"issues"`
	Dimensions    []ComparedDimension `json:"dimensions"`
}

type ComparisonSide struct {
	SessionID  string             `json:"session_id"`
	Version    int                `json:"version"`
	Versions   []int              `json:"versions"`
	QuestionID string             `json:"question_id"`
	Text       string             `json:"text"`
	Model      string             `json:"model"`
	Answers    []ComparisonAnswer `json:"answers"`
}

type ComparisonAnswer struct {
	ID    int64                `json:"id"`
	Text  string               `json:"text"`
	Audio *storage.AnswerAudio `json:"audio,omitempty"`
}

type ComparedDimension struct {
	Name   string           `json:"name"`
	Source *ComparisonGrade `json:"source"`
	Retake *ComparisonGrade `json:"retake"`
	Delta  *float64         `json:"delta,omitempty"`
	Issues []string         `json:"issues"`
}

type ComparisonGrade struct {
	Weight   *float64                   `json:"weight"`
	Criteria string                     `json:"criteria"`
	Feedback *storage.DimensionFeedback `json:"feedback,omitempty"`
}

// All criteria must agree, independent of their order. Insufficient evidence
// for one dimension does not suppress a verified result for another.
func CompareRetake(pair *storage.ComparisonPair) Comparison {
	c := Comparison{OriginVersion: pair.OriginVersion, Issues: []string{}, Dimensions: []ComparedDimension{}}
	a := c.readSide(&c.Source, pair.Source, "原场")
	b := c.readSide(&c.Retake, pair.Retake, "重练")
	if c.Source.Text != c.Retake.Text || pair.Source.Asked.Kind != pair.Retake.Asked.Kind {
		c.issue("两侧题面或题目类型不同")
	}
	if strings.TrimSpace(c.Source.Model) != "" && strings.TrimSpace(c.Retake.Model) != "" && c.Source.Model != c.Retake.Model {
		c.issue("评分模型不同")
	}
	// Both sides are fully checked before any row gets a delta. A later
	// criterion mismatch must suppress earlier differences as well.
	for _, name := range dimensionNames(pair.Source.Report, pair.Retake.Report) {
		x, y := a[name], b[name]
		if x == nil || y == nil {
			c.issue("评分维度不同")
		} else {
			if x.Weight != nil && y.Weight != nil && *x.Weight != *y.Weight {
				c.issue(name + "：权重不同")
			}
			if strings.TrimSpace(x.Criteria) != "" && strings.TrimSpace(y.Criteria) != "" && x.Criteria != y.Criteria {
				c.issue(name + "：标准不同")
			}
		}
		c.Dimensions = append(c.Dimensions, ComparedDimension{Name: name, Source: x, Retake: y, Issues: []string{}})
	}
	for i := range c.Dimensions {
		d := &c.Dimensions[i]
		d.check(d.Source, "原场")
		d.check(d.Retake, "重练")
		if len(c.Issues) == 0 && len(d.Issues) == 0 {
			delta := *d.Retake.Feedback.Score - *d.Source.Feedback.Score
			d.Delta = &delta
		}
	}
	return c
}

func dimensionNames(reports ...storage.Score) []string {
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] && strings.TrimSpace(name) != "" {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, r := range reports {
		for _, d := range r.Basis.Rubric {
			add(d.Name)
		}
		for _, d := range r.Dimensions {
			add(d.Name)
		}
	}
	return names
}

func (c *Comparison) issue(reason string) {
	if !slices.Contains(c.Issues, reason) {
		c.Issues = append(c.Issues, reason)
	}
}

func (d *ComparedDimension) check(g *ComparisonGrade, label string) {
	switch {
	case g == nil:
		d.Issues = append(d.Issues, label+"没有此维度")
	case g.Feedback == nil:
		d.Issues = append(d.Issues, label+"缺少可核实的逐题分数或原句依据")
	case g.Feedback.Status == "not_applicable":
		d.Issues = append(d.Issues, label+"该维度不适用")
	case g.Feedback.Status == "insufficient_evidence":
		d.Issues = append(d.Issues, label+"证据不足")
	}
}

func (c *Comparison) readSide(out *ComparisonSide, m storage.ComparisonMaterial, label string) map[string]*ComparisonGrade {
	sc := m.Report
	basis := sc.Basis
	*out = ComparisonSide{SessionID: sc.SessionID, Version: sc.Version, Versions: m.Versions, Model: basis.Model, QuestionID: m.Asked.ID, Text: m.Asked.Text, Answers: []ComparisonAnswer{}}
	if strings.TrimSpace(basis.Model) == "" {
		c.issue(label + "评分模型未知")
	}
	grades := c.conditions(sc, label)
	if basis.Feedback == nil {
		c.issue(label + "缺少逐题评价")
		return grades
	}
	var q *storage.QuestionResult
	for i := range basis.Feedback.Questions {
		item := &basis.Feedback.Questions[i]
		if item.ID == m.Asked.ID {
			if q != nil {
				c.issue(label + "题目编号重复")
				return grades
			}
			q = item
		}
	}
	if q == nil || m.Asked.ID == "" {
		c.issue(label + "本版没有同一题目")
		return grades
	}
	if q.Text != m.Asked.Text || strings.TrimSpace(q.Text) == "" || q.Kind != m.Asked.Kind || (q.Kind != "question" && q.Kind != "followup") {
		c.issue(label + "题面无法核实")
		return grades
	}
	answers := make(map[int64]string)
	assigned, submitted := map[int64]bool{}, map[int64]bool{}
	for _, mid := range q.AnswerIDs {
		assigned[mid] = true
	}
	for _, mid := range basis.AnswerMessageIDs {
		submitted[mid] = true
	}
	for i := range basis.Feedback.Questions {
		other := &basis.Feedback.Questions[i]
		if other == q {
			continue
		}
		for _, mid := range other.AnswerIDs {
			if assigned[mid] {
				delete(assigned, mid)
				c.issue(label + "回答归属依据冲突")
			}
		}
	}
	for _, msg := range m.Messages {
		if msg.Role == "user" && assigned[msg.ID] {
			out.Answers = append(out.Answers, ComparisonAnswer{ID: msg.ID, Text: msg.Content, Audio: m.Recordings[msg.ID]})
			if submitted[msg.ID] {
				answers[msg.ID] = msg.Content
			}
		}
	}
	if q.State != "answered" {
		reason := map[string]string{"pending_question": "题面待确认", "pending_answer": "回答归属待确认", "unanswered": "本题未回答", "no_rubric": "本题没有评分维度"}[q.State]
		if reason == "" {
			reason = "题目状态未知"
		}
		c.issue(label + reason)
		return grades
	}
	if len(answers) != len(q.AnswerIDs) {
		c.issue(label + "回答或送评依据不完整")
	}
	seen := make(map[string]bool)
	for i := range q.Dimensions {
		d := &q.Dimensions[i]
		g := grades[d.Name]
		if g == nil || seen[d.Name] {
			c.issue(label + "逐题评价维度不一致或重复")
			continue
		}
		seen[d.Name] = true
		if validFeedback(*d, answers) {
			g.Feedback = d
		}
	}
	return grades
}

func (c *Comparison) conditions(sc storage.Score, label string) map[string]*ComparisonGrade {
	grades := make(map[string]*ComparisonGrade)
	for _, d := range sc.Basis.Rubric {
		if strings.TrimSpace(d.Name) == "" || grades[d.Name] != nil {
			c.issue(label + "评分维度缺失或重复")
			continue
		}
		if d.Weight == nil || *d.Weight < 0 {
			c.issue(label + " " + d.Name + "：权重未知或无效")
		}
		if strings.TrimSpace(d.Criteria) == "" {
			c.issue(label + " " + d.Name + "：标准未知")
		}
		grades[d.Name] = &ComparisonGrade{Weight: d.Weight, Criteria: d.Criteria}
	}
	recorded := make(map[string]bool)
	for _, d := range sc.Dimensions {
		if grades[d.Name] == nil || recorded[d.Name] {
			c.issue(label + "评分维度记录不完整")
		}
		if grades[d.Name] == nil {
			grades[d.Name] = &ComparisonGrade{}
		}
		recorded[d.Name] = true
	}
	if len(grades) == 0 || len(recorded) != len(grades) {
		c.issue(label + "评分维度记录不完整")
	}
	return grades
}

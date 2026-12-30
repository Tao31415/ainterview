package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Tao31415/ainterview/core/internal/interview"
)

// Only this relation refers back to the original session. Neither answers nor
// scores nor the original practice are part of a retake's opening snapshot.
const retakeSchema = `
CREATE TABLE IF NOT EXISTS session_retakes (
    session_id TEXT PRIMARY KEY,
    source_session_id TEXT NOT NULL,
    report_version INTEGER NOT NULL,
    question_id TEXT NOT NULL,
    request_id TEXT NOT NULL UNIQUE
);
CREATE INDEX IF NOT EXISTS retakes_by_source ON session_retakes(source_session_id);
CREATE TABLE IF NOT EXISTS retake_comparisons (
    session_id TEXT PRIMARY KEY REFERENCES session_retakes(session_id) ON DELETE CASCADE,
    source_version INTEGER NOT NULL,
    retake_version INTEGER NOT NULL
);
`

type RetakeSource struct {
	SessionID     string `json:"session_id"`
	ReportVersion int    `json:"report_version"`
	QuestionID    string `json:"question_id"`
}

type RetakeRequest struct {
	RetakeSource
	RequestID string
}

var (
	ErrRetakeDuplicate = errors.New("这次重练请求已处理，请查看历史会话。")
	ErrRetakeReport    = errors.New("找不到指定会话或报告版本，请重新选择。")
	ErrRetakeQuestion  = errors.New("无法核实这版报告的题面，请先确认题面并重跑评分。")
	ErrRetakeRubric    = errors.New("本版评分维度、权重或标准不完整，无法按原条件重练。")
)

func (s *Store) SessionRetake(id string) (*RetakeSource, error) {
	var source RetakeSource
	err := s.db.QueryRow("SELECT source_session_id,report_version,question_id FROM session_retakes WHERE session_id=?", id).Scan(&source.SessionID, &source.ReportVersion, &source.QuestionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &source, nil
}

// The question and criteria belong to the same immutable report. In particular,
// never substitute another version, the current question bank or the opening rubric.
func (r RetakeRequest) resolve(tx *sql.Tx) (PracticeConfig, QuestionResult, error) {
	var raw sql.NullString
	var basis ReportBasis
	var q QuestionResult
	p := PracticeConfig{ID: "retake", Name: "同题重练", Persona: "仅提原题，不追加追问。"}
	var duplicate bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM session_retakes WHERE request_id=?)", r.RequestID).Scan(&duplicate); err != nil {
		return p, q, err
	}
	if duplicate {
		return p, q, ErrRetakeDuplicate
	}
	var scoreID int64
	err := tx.QueryRow(`SELECT scores.id,scores.basis FROM scores JOIN sessions ON sessions.id=scores.session_id
        WHERE sessions.id=? AND sessions.ended_at IS NOT NULL AND scores.version=?`, r.SessionID, r.ReportVersion).Scan(&scoreID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, q, ErrRetakeReport
	}
	if err != nil {
		return p, q, err
	}
	if !raw.Valid || json.Unmarshal([]byte(raw.String), &basis) != nil || basis.Feedback == nil {
		return p, q, ErrRetakeQuestion
	}
	for _, result := range basis.Feedback.Questions {
		if result.ID == r.QuestionID {
			if q.ID != "" {
				return p, q, ErrRetakeQuestion
			}
			q = result
		}
	}
	switch q.State {
	case "no_rubric":
		return p, q, ErrRetakeRubric
	case "answered", "pending_answer", "unanswered":
	default:
		return p, q, ErrRetakeQuestion
	}
	// Use the original span as a cross-check only. Assignments and later
	// changes to the review never supply a replacement question or answer.
	review, err := loadReview(tx, r.SessionID)
	if err != nil {
		return p, q, ErrRetakeQuestion
	}
	if asked := review.question(q.ID); asked == nil || asked.Text != q.Text || strings.TrimSpace(q.Text) == "" || (q.Kind != "question" && q.Kind != "followup") {
		return p, q, ErrRetakeQuestion
	}
	// A partial legacy report must not inherit a missing criterion from
	// today's settings. Cross-check each name without assuming score order.
	names := make(map[string]bool)
	for _, d := range basis.Rubric {
		names[d.Name] = true
		if d.Weight == nil {
			return p, q, ErrRetakeRubric
		}
		p.Rubric = append(p.Rubric, interview.RubricDimension{Name: d.Name, Weight: *d.Weight, Criteria: d.Criteria})
	}
	if len(p.Rubric) == 0 || validatePracticeConfig(p) != nil {
		return p, q, ErrRetakeRubric
	}
	rows, err := tx.Query("SELECT name FROM dimension_scores WHERE session_id=? AND score_id=?", r.SessionID, scoreID)
	if err != nil {
		return p, q, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return p, q, err
		}
		if !names[name] {
			return p, q, ErrRetakeRubric
		}
		delete(names, name)
	}
	if err := rows.Err(); err != nil {
		return p, q, err
	}
	if len(names) > 0 {
		return p, q, ErrRetakeRubric
	}
	return p, q, nil
}

func (r RetakeRequest) save(tx *sql.Tx, id string, q QuestionResult, created int64) error {
	_, err := tx.Exec("INSERT INTO session_retakes(session_id,source_session_id,report_version,question_id,request_id) VALUES(?,?,?,?,?)", id, r.SessionID, r.ReportVersion, r.QuestionID, r.RequestID)
	if err != nil {
		return err
	}
	_, err = insertTurn(tx, id, Turn{Role: "assistant", Source: "opening", Text: q.Text, Spans: []interview.Span{{Kind: q.Kind, End: utf8.RuneCountInString(q.Text)}}}, created)
	return err
}

func (s *Store) StartRetake(request RetakeRequest, mode, playback string) (string, error) {
	return s.startPractice(PracticeConfig{}, mode, playback, &request)
}

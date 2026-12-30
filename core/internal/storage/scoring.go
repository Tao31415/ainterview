package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Tao31415/ainterview/core/internal/interview"
)

const (
	ScoreRunning = "scoring"
	ScoreSuccess = "success"
	ScoreFailed  = "failed"
	ScoreSkipped = "skipped"
)

// ScoreState describes the current attempt independently of the last valid
// score. Older sessions may have a score but no information about attempts.
type ScoreState struct {
	Status  string `json:"score_status,omitempty"`
	Attempt int    `json:"score_attempt,omitempty"`
	Error   string `json:"score_error,omitempty"`
}

// ScoreConditions deliberately excludes credentials and the service URL.
type ScoreConditions struct {
	Scope    *ScoringScope               `json:"scope,omitempty"`
	Endpoint string                      `json:"endpoint"`
	Model    string                      `json:"model"`
	Rubric   []interview.RubricDimension `json:"rubric"`
}

func HasAnswer(messages []Message) bool {
	for _, m := range messages {
		if m.Role == "user" && strings.TrimSpace(m.Content) != "" {
			return true
		}
	}
	return false
}

// SessionReports returns newest first, independently of the last attempt's status.
func (s *Store) SessionReports(id string) (ScoreState, []Score, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return ScoreState{}, nil, err
	}
	defer tx.Rollback()
	return s.sessionReports(tx, id, false)
}

func (s *Store) scoringState(tx *sql.Tx, id string) (ScoreState, error) {
	var state ScoreState
	err := tx.QueryRow("SELECT status, attempt, failure FROM scoring_jobs WHERE session_id=?", id).Scan(&state.Status, &state.Attempt, &state.Error)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ScoreState{}, err
	}
	return s.visibleState(id, state), nil
}

func (s *Store) sessionReports(tx *sql.Tx, id string, latestOnly bool) (ScoreState, []Score, error) {
	state, err := s.scoringState(tx, id)
	if err != nil {
		return ScoreState{}, nil, err
	}
	reports, err := readReports(tx, id, latestOnly)
	if state.Status == "" && len(reports) > 0 {
		state.Status = ScoreSuccess
	}
	return state, reports, err
}

func (s *Store) SessionScore(id string) (ScoreState, Score, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return ScoreState{}, Score{}, err
	}
	defer tx.Rollback()
	state, reports, err := s.sessionReports(tx, id, true)
	if len(reports) == 0 {
		return state, Score{}, err
	}
	return state, reports[0], err
}

func (s *Store) Score(id string) (Score, error) {
	_, score, err := s.SessionScore(id)
	return score, err
}

// When SQLite itself is unavailable, keep the failure visible and retryable.
// On restart the persisted running attempt is recovered as interrupted.
func (s *Store) visibleState(id string, state ScoreState) ScoreState {
	if state.Status == ScoreRunning {
		if prior, ok := s.failedWrites.Load(id); ok && prior.(ScoreState).Attempt == state.Attempt {
			return prior.(ScoreState)
		}
	}
	return state
}

// CompleteScoring commits a successful result and status together. A failed
// attempt updates only its status and never touches a previous valid score.
func (s *Store) CompleteScoring(id string, attempt int, score Score, failure string) string {
	if err := s.commitScoring(id, attempt, score, failure); err != nil {
		if failure == "" {
			failure = "评分保存失败，请检查本机存储后重试。"
			if s.commitScoring(id, attempt, Score{}, failure) == nil {
				return failure
			}
		}
		s.failedWrites.Store(id, ScoreState{Status: ScoreFailed, Attempt: attempt, Error: failure})
	}
	return failure
}

func (s *Store) commitScoring(id string, attempt int, score Score, failure string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	status := ScoreFailed
	if failure == "" {
		if score.SessionID != id {
			return errors.New("wrong scoring session")
		}
		status = ScoreSuccess
	}
	var raw string
	err = tx.QueryRow("UPDATE scoring_jobs SET status=?, failure=? WHERE session_id=? AND status=? AND attempt=? RETURNING conditions", status, failure, id, ScoreRunning, attempt).Scan(&raw)
	if err != nil {
		return err
	}
	if failure == "" {
		// This is the exact job used by the scorer, including a retry after
		// config reload. Project only report fields, preserving submitted IDs.
		var basis ReportBasis
		if err := json.Unmarshal([]byte(raw), &basis); err != nil {
			return err
		}
		basis.AnswerMessageIDs = score.Basis.AnswerMessageIDs
		basis.Feedback = score.Basis.Feedback
		score.Basis = basis
		if err := saveScore(tx, score); err != nil {
			return err
		}
	}
	return tx.Commit()
}

var ErrNoAnswers = errors.New("no available answers")

// StartScoring claims exactly one attempt. For a retry the previous attempt
// number is a precondition, even when the new attempt also fails immediately.
// Resolve the saved rubric and review in the transaction claiming a rerun.
// Attempts start at zero for imported sessions with no job.
func (s *Store) StartScoring(id string, attempt int, rerun *Rerun) (int, ScoreConditions, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, ScoreConditions{}, err
	}
	defer tx.Rollback()
	var raw string
	var row *sql.Row
	if rerun == nil {
		expected := ScoreFailed
		if prior, ok := s.failedWrites.Load(id); ok && prior.(ScoreState).Attempt == attempt {
			expected = ScoreRunning
		}
		row = tx.QueryRow(`
            UPDATE scoring_jobs SET status=?, attempt=attempt+1, failure=''
            WHERE session_id=? AND status=? AND attempt=?
            AND EXISTS (SELECT 1 FROM sessions WHERE id=scoring_jobs.session_id AND ended_at IS NOT NULL)
            RETURNING attempt, conditions`, ScoreRunning, id, expected, attempt)
	} else {
		scope, err := captureScope(tx, id)
		if err != nil {
			return 0, ScoreConditions{}, err
		}
		state, err := s.rerunState(tx, id)
		if err != nil {
			return 0, ScoreConditions{}, err
		}
		if attempt >= 0 && state.Attempt != attempt {
			return 0, ScoreConditions{}, ErrScoringChanged
		}
		conditions, err := rerun.resolve(tx, id, attempt, scope)
		if err != nil {
			return 0, ScoreConditions{}, err
		}
		data, err := json.Marshal(conditions)
		if err != nil {
			return 0, ScoreConditions{}, err
		}
		row = tx.QueryRow(`
            INSERT INTO scoring_jobs(session_id,status,attempt,conditions) VALUES (?,?,1,?)
            ON CONFLICT(session_id) DO UPDATE SET
                status=excluded.status,attempt=attempt+1,failure='',conditions=excluded.conditions
            WHERE attempt=?
            RETURNING attempt, conditions`, id, ScoreRunning, string(data), state.Attempt)
	}
	var saved ScoreConditions
	if err := row.Scan(&attempt, &raw); err != nil {
		return 0, saved, err
	}
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return 0, saved, err
	}
	// Older failed jobs have no grouping. Capture it once on their first retry.
	if saved.Scope == nil {
		scope, err := captureScope(tx, id)
		if err != nil {
			return 0, saved, err
		}
		saved.Scope = scope
		data, err := json.Marshal(saved)
		if err != nil {
			return 0, saved, err
		}
		if _, err = tx.Exec("UPDATE scoring_jobs SET conditions=? WHERE session_id=?", string(data), id); err != nil {
			return 0, saved, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, ScoreConditions{}, err
	}
	s.failedWrites.Delete(id)
	return attempt, saved, nil
}

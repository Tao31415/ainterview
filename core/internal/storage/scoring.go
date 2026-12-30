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

// Read the current attempt and the latest valid result at the same instant.
func (s *Store) SessionScore(id string) (ScoreState, Score, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return ScoreState{}, Score{}, err
	}
	defer tx.Rollback()
	return s.sessionScore(tx, id)
}

func (s *Store) sessionScore(tx *sql.Tx, id string) (ScoreState, Score, error) {
	var state ScoreState
	err := tx.QueryRow("SELECT status, attempt, failure FROM scoring_jobs WHERE session_id=?", id).Scan(&state.Status, &state.Attempt, &state.Error)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ScoreState{}, Score{}, err
	}
	score, err := readScore(tx, id)
	if state.Status == "" && score.SessionID != "" {
		state.Status = ScoreSuccess
	}
	return s.visibleState(id, state), score, err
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
	result, err := tx.Exec("UPDATE scoring_jobs SET status=?, failure=? WHERE session_id=? AND status=? AND attempt=?", status, failure, id, ScoreRunning, attempt)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("scoring attempt no longer active")
	}
	if failure == "" {
		if err := saveScore(tx, score); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// StartScoring claims exactly one attempt. For a retry the previous attempt
// number is a precondition, even when the new attempt also fails immediately.
// A legacy rerun supplies its own conditions and still shares the running guard.
func (s *Store) StartScoring(id string, attempt int, rerun *ScoreConditions) (int, ScoreConditions, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, ScoreConditions{}, err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRow("SELECT 1 FROM sessions WHERE id=? AND ended_at IS NOT NULL", id).Scan(&exists); err != nil {
		return 0, ScoreConditions{}, err
	}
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
            RETURNING attempt, conditions`, ScoreRunning, id, expected, attempt)
	} else {
		data, err := json.Marshal(rerun)
		if err != nil {
			return 0, ScoreConditions{}, err
		}
		row = tx.QueryRow(`
            INSERT INTO scoring_jobs(session_id,status,attempt,conditions) VALUES (?,?,1,?)
            ON CONFLICT(session_id) DO UPDATE SET
                status=excluded.status,attempt=attempt+1,failure='',conditions=excluded.conditions
            WHERE status NOT IN (?,?) AND (? = -1 OR (status=? AND attempt=?))
            RETURNING attempt, conditions`, id, ScoreRunning, string(data), ScoreRunning, ScoreSkipped, attempt, ScoreSuccess, attempt)
	}
	var saved ScoreConditions
	if err := row.Scan(&attempt, &raw); err != nil {
		return 0, saved, err
	}
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return 0, saved, err
	}
	if err := tx.Commit(); err != nil {
		return 0, ScoreConditions{}, err
	}
	s.failedWrites.Delete(id)
	return attempt, saved, nil
}

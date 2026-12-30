package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Tao31415/ainterview/core/internal/audio"
)

// Total and Pending describe only the inputs outstanding at the first end.
// A gap's one-based position counts user inputs in the indicated phase.
type Finalization struct {
	DeadlineAt int64          `json:"deadline_at"`
	Total      int            `json:"total"`
	Pending    int            `json:"pending"`
	Missing    []MissingInput `json:"missing,omitempty"`
	SaveFailed bool           `json:"save_failed,omitempty"`
}

type MissingInput struct {
	BeforeEnd bool   `json:"before_end,omitempty"`
	Position  int    `json:"position"`
	Reason    string `json:"reason"`
}

// A checkpoint keeps ready text in its original position even when an earlier
// utterance is still in flight. Only the public progress survives completion.
type Checkpoint struct {
	Finalization
	Tail []FinalInput `json:"tail"`
}

type FinalInput struct {
	Recording *audio.Recording `json:"recording,omitempty"`
	Source    string           `json:"source,omitempty"`
	Ready     bool             `json:"ready"`
	Text      string           `json:"text,omitempty"`
	Missing   string           `json:"missing,omitempty"`
}

// The checkpoint must survive even when SQLite cannot take the writer lock.
// Like the recording, it belongs to one session. Only an open session can
// recover it; a committed ended_at always wins over a leftover file.
func (s *Store) checkpointPath(id string) string {
	return filepath.Join(s.audioDir, id+".finalizing.json")
}

func (s *Store) loadCheckpoint(id string) error {
	data, err := os.ReadFile(s.checkpointPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var cp Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return err
	}
	if cp.DeadlineAt == 0 || len(cp.Tail) != cp.Total {
		return errors.New("invalid session checkpoint")
	}
	s.interrupted = &cp
	return nil
}

// InterruptedFinalization returns the checkpoint found when the store opened.
func (s *Store) InterruptedFinalization() *Checkpoint { return s.interrupted }

func (s *Store) Finalization(id string) (*Finalization, error) {
	return readFinalization(s.db, id)
}

func readFinalization(q interface {
	QueryRow(string, ...any) *sql.Row
}, id string) (*Finalization, error) {
	var raw string
	err := q.QueryRow("SELECT progress FROM finalizations WHERE session_id = ?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var info Finalization
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// A recognition failure can arrive before the end request. Keep it separate
// from transcript text, and include it in the checkpoint even if SQLite is busy.
func (s *Store) RecordGap(reason string) error {
	var answers int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user'", s.sessionID).Scan(&answers); err != nil {
		return err
	}
	s.gaps = append(s.gaps, MissingInput{Position: answers + len(s.gaps) + 1, Reason: reason, BeforeEnd: true})
	data, err := json.Marshal(Finalization{Missing: s.gaps})
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT OR REPLACE INTO finalizations(session_id,progress) VALUES (?,?)", s.sessionID, string(data))
	return err
}

func (s *Store) EarlierGaps() []MissingInput {
	return append([]MissingInput(nil), s.gaps...)
}

// SaveCheckpoint replaces the whole tail atomically, with owner-only access.
// The previous version remains usable if writing or syncing the new one fails.
func (s *Store) SaveCheckpoint(info *Finalization, tail []FinalInput) error {
	s.finalizeMu.Lock()
	defer s.finalizeMu.Unlock()
	if s.closed || s.sessionID == "" {
		return errors.New("no open session")
	}
	f, err := os.CreateTemp(s.audioDir, ".finalizing-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(Checkpoint{Finalization: *info, Tail: tail})
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), s.checkpointPath(s.sessionID))
}

// CompleteFinalization commits the ordered tail, completeness report and
// ended_at together. A failed attempt leaves the same session open for retry.
func (s *Store) CompleteFinalization(info *Finalization, tail []FinalInput, conditions *ScoreConditions) ([]Message, ScoreState, error) {
	s.finalizeMu.Lock()
	defer s.finalizeMu.Unlock()
	if s.closed || s.sessionID == "" || info.Pending != 0 || info.Total != len(tail) {
		return nil, ScoreState{}, errors.New("session not ready to finalize")
	}
	state, err := json.Marshal(info)
	if err != nil {
		return nil, ScoreState{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, ScoreState{}, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	// A prior attempt to stop the opening may itself have hit the write lock.
	// Include its final state in the same commit as the end of the session.
	var opening any
	if s.opening != nil {
		raw, err := json.Marshal(s.opening)
		if err != nil {
			return nil, ScoreState{}, err
		}
		opening = string(raw)
	}
	result, err := tx.Exec("UPDATE sessions SET ended_at = ?, opening = ? WHERE id = ? AND ended_at IS NULL", now, opening, s.sessionID)
	if err != nil {
		return nil, ScoreState{}, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, ScoreState{}, err
	}
	if n != 1 {
		return nil, ScoreState{}, errors.New("session no longer open")
	}
	for _, in := range tail {
		if in.Missing != "" {
			continue
		}
		turn := Turn{Role: "user", Text: in.Text, Source: in.Source, Recording: in.Recording}
		if _, err := insertTurn(tx, s.sessionID, turn, now); err != nil {
			return nil, ScoreState{}, err
		}
	}
	if _, err := tx.Exec("INSERT OR REPLACE INTO finalizations (session_id, progress) VALUES (?, ?)", s.sessionID, string(state)); err != nil {
		return nil, ScoreState{}, err
	}
	msgs, err := readMessages(tx, s.sessionID)
	if err != nil {
		return nil, ScoreState{}, err
	}
	review, err := newReview(tx, s.sessionID)
	if err != nil {
		return nil, ScoreState{}, err
	}
	if err := saveReview(tx, s.sessionID, review); err != nil {
		return nil, ScoreState{}, err
	}
	job := ScoreState{Status: ScoreSkipped}
	if conditions != nil && HasAnswer(msgs) {
		conditions.Scope = scoringScope(review)
		job = ScoreState{Status: ScoreRunning, Attempt: 1}
	} else {
		conditions = nil
	}
	raw, err := json.Marshal(conditions)
	if err != nil {
		return nil, ScoreState{}, err
	}
	if _, err := tx.Exec("INSERT INTO scoring_jobs (session_id,status,attempt,conditions) VALUES (?,?,?,?)", s.sessionID, job.Status, job.Attempt, string(raw)); err != nil {
		return nil, ScoreState{}, err
	}
	if err := tx.Commit(); err != nil {
		return nil, ScoreState{}, err
	}
	_ = os.Remove(s.checkpointPath(s.sessionID))
	s.clearSession()
	return msgs, job, nil
}

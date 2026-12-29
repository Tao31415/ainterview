package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Finalization describes only the inputs still outstanding at the first end.
// Positions are one-based within that ordered tail, including queued text.
type Finalization struct {
	DeadlineAt int64          `json:"deadline_at"`
	Total      int            `json:"total"`
	Pending    int            `json:"pending"`
	Missing    []MissingInput `json:"missing,omitempty"`
	SaveFailed bool           `json:"save_failed,omitempty"`
}

type MissingInput struct {
	Position int    `json:"position"`
	Reason   string `json:"reason"`
}

// A checkpoint keeps ready text in its original position even when an earlier
// utterance is still in flight. Only the public progress survives completion.
type Checkpoint struct {
	Finalization
	Tail []FinalInput `json:"tail"`
}

type FinalInput struct {
	Ready   bool   `json:"ready"`
	Text    string `json:"text,omitempty"`
	Missing string `json:"missing,omitempty"`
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
	var raw string
	err := s.db.QueryRow("SELECT progress FROM finalizations WHERE session_id = ?", id).Scan(&raw)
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
func (s *Store) CompleteFinalization(info *Finalization, tail []FinalInput) error {
	s.finalizeMu.Lock()
	defer s.finalizeMu.Unlock()
	if s.closed || s.sessionID == "" || info.Pending != 0 || info.Total != len(tail) {
		return errors.New("session not ready to finalize")
	}
	state, err := json.Marshal(info)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	result, err := tx.Exec("UPDATE sessions SET ended_at = ? WHERE id = ? AND ended_at IS NULL", now, s.sessionID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("session no longer open")
	}
	for _, in := range tail {
		if in.Missing != "" {
			continue
		}
		if _, err := tx.Exec("INSERT INTO messages (session_id,role,content,created_at) VALUES (?,'user',?,?)", s.sessionID, in.Text, now); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT INTO finalizations (session_id, progress) VALUES (?, ?)", s.sessionID, string(state)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_ = os.Remove(s.checkpointPath(s.sessionID))
	s.clearSession()
	return nil
}

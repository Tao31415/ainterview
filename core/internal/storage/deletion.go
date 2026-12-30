package storage

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
)

const (
	DeleteAudio   = "audio"
	DeleteSession = "session"
)

var ErrDeletionConflict = errors.New("session not ended or another cleanup pending")

// Pending rows survive removal of the session. Never store a path, transcript,
// score or practice snapshot here. Only the original scope may be retried.
const cleanupSchema = `
CREATE TABLE IF NOT EXISTS session_cleanups (
 session_id TEXT PRIMARY KEY,
 scope TEXT NOT NULL CHECK(scope IN ('audio','session'))
);`

type Cleanup struct {
	SessionID string `json:"session_id"`
	Scope     string `json:"scope"`
}

func (s *Store) PendingCleanups() ([]Cleanup, error) {
	rows, err := s.db.Query("SELECT session_id,scope FROM session_cleanups ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Cleanup{}
	for rows.Next() {
		var item Cleanup
		if err := rows.Scan(&item.SessionID, &item.Scope); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// Delete removes access and records the remaining file work atomically. Do
// not touch files before committing. A crash or unlink failure can then be
// retried even if the session no longer exists. The second phase is idempotent.
func (s *Store) Delete(item Cleanup) (pending bool, err error) {
	id := item.SessionID
	if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." || (item.Scope != DeleteAudio && item.Scope != DeleteSession) {
		return false, sql.ErrNoRows
	}
	s.cleanupMu.Lock()
	defer s.cleanupMu.Unlock()
	if err := s.commitDeletion(item); err != nil {
		return false, err
	}
	if item.Scope == DeleteSession {
		s.failedWrites.Delete(id)
	}
	if err := s.removeSessionFiles(id); err != nil {
		return true, nil
	}
	// Failure to clear the marker also needs a retry, even if both files
	// have gone. Absence is success the next time through.
	if _, err := s.db.Exec("DELETE FROM session_cleanups WHERE session_id=? AND scope=?", id, item.Scope); err != nil {
		return true, nil
	}
	return false, nil
}

func (s *Store) commitDeletion(item Cleanup) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := item.SessionID
	var scope string
	err = tx.QueryRow("SELECT scope FROM session_cleanups WHERE session_id=?", id).Scan(&scope)
	if err == nil {
		if scope != item.Scope {
			return ErrDeletionConflict
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var ended bool
	if err := tx.QueryRow("SELECT ended_at IS NOT NULL FROM sessions WHERE id=?", id).Scan(&ended); err != nil {
		return err
	}
	if !ended {
		return ErrDeletionConflict
	}

	// Legacy connections may have foreign key enforcement disabled. Delete the
	// message children first, while we can still locate them via this session.
	queries := []string{
		"DELETE FROM answer_recordings WHERE message_id IN (SELECT id FROM messages WHERE session_id=?)",
	}
	if item.Scope == DeleteAudio {
		queries = append(queries, "UPDATE sessions SET recording_deleted=1 WHERE id=?")
	} else {
		queries = append(queries,
			"DELETE FROM review_sources WHERE message_id IN (SELECT id FROM messages WHERE session_id=?)",
			"DELETE FROM session_reviews WHERE session_id=?",
			"DELETE FROM retake_comparisons WHERE session_id IN (SELECT session_id FROM session_retakes WHERE session_id=?1 OR source_session_id=?1)",
			"DELETE FROM session_retakes WHERE session_id=?1 OR source_session_id=?1",
			"DELETE FROM messages WHERE session_id=?",
			"DELETE FROM dimension_scores WHERE session_id=?",
			"DELETE FROM scores WHERE session_id=?",
			"DELETE FROM scoring_jobs WHERE session_id=?",
			"DELETE FROM finalizations WHERE session_id=?",
			"DELETE FROM sessions WHERE id=?",
		)
	}
	for _, query := range queries {
		if _, err := tx.Exec(query, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT INTO session_cleanups(session_id,scope) VALUES(?,?)", id, item.Scope); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) removeSessionFiles(id string) error {
	root, err := os.OpenRoot(s.audioDir)
	if err != nil {
		return err
	}
	defer root.Close()
	// An ended session never needs a leftover recovery checkpoint. It may
	// contain recording positions as well as the last transcribed inputs.
	for _, suffix := range []string{".pcm", ".finalizing.json"} {
		name := id + suffix
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("unexpected session file type")
		}
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *Store) RecordingDeleted(id string) (bool, error) {
	var deleted bool
	err := s.db.QueryRow("SELECT recording_deleted FROM sessions WHERE id=?", id).Scan(&deleted)
	return deleted, err
}

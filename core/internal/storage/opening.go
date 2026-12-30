package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"strings"
	"time"
)

// Opening is absent for sessions started by older clients. Question identifies
// the committed first question even when another assistant turn follows it.
type Opening struct {
	SingleQuestion bool   `json:"single_question,omitempty"`
	Text           string `json:"text"`
	Audio          string `json:"audio"`
	Question       string `json:"question,omitempty"`
	Message        string `json:"message,omitempty"`
	PlaybackID     string `json:"playback_id,omitempty"`
	RetryClosed    bool   `json:"retry_closed,omitempty"`
	Attempt        int    `json:"attempt"`
}

func (s *Store) StartSessionWithOpening(p PracticeConfig, voice bool) (string, error) {
	mode := "text"
	if voice {
		mode = "voice"
	}
	return s.StartPractice(p, mode, "whole")
}

// ActiveOpening returns a copy. As with ActivePracticeConfig, the caller
// serializes transitions for the single active session.
func (s *Store) ActiveOpening() *Opening {
	if s.opening == nil {
		return nil
	}
	o := *s.opening
	return &o
}

func (s *Store) SessionOpening(id string) (*Opening, error) {
	var raw sql.NullString
	if err := s.db.QueryRow("SELECT opening FROM sessions WHERE id=?", id).Scan(&raw); err != nil {
		return nil, err
	}
	if !raw.Valid {
		return nil, nil
	}
	var o Opening
	if err := json.Unmarshal([]byte(raw.String), &o); err != nil {
		return nil, err
	}
	return &o, nil
}

// Interrupt leaves an explicit retry available, without replaying on recovery.
func (o *Opening) Interrupt() {
	if o.Text == "pending" {
		o.Text = "failed"
		o.Message = "开场中断，请重试开场。"
	} else if o.Audio == "pending" {
		o.Audio = "failed"
		o.Message = "播报中断，可继续作答或重试播报。"
	}
}

func (s *Store) restoreOpening(id string) error {
	o, err := s.SessionOpening(id)
	if err != nil {
		return err
	}
	s.opening = o
	if o == nil || (o.Text != "pending" && o.Audio != "pending") {
		return nil
	}
	interrupted := *o
	interrupted.Interrupt()
	return s.SaveOpening(id, interrupted)
}

// SaveOpening commits the first complete question and its ready state in the
// same transaction. Audio retries only update state, never the transcript.
func (s *Store) SaveOpening(id string, o Opening) error {
	return s.SaveOpeningSpans(id, o, nil)
}
func (s *Store) SaveOpeningSpans(id string, o Opening, spans []interview.Span) error {
	prev := s.opening
	if id == "" || s.sessionID != id || prev == nil {
		return errors.New("no active opening")
	}
	publish := prev.Text == "pending" && o.Text == "ready"
	if publish {
		if strings.TrimSpace(o.Question) == "" {
			return errors.New("empty opening question")
		}
	} else if o.Question != prev.Question || ((prev.Text == "ready" || prev.Text == "skipped" || o.Text == "ready") && o.Text != prev.Text) {
		return errors.New("invalid opening transition")
	}
	if err := s.persistOpening(id, o, publish, spans); err != nil {
		// A worker that failed to commit no longer exists. Keep only the last
		// committed question, and expose a retry even while SQLite is busy.
		if o.Text == "skipped" || o.Audio == "skipped" && prev.Text == "ready" || o.RetryClosed {
			s.opening = &o
		} else {
			prev.Interrupt()
		}
		s.opening.Message = "开场状态未能保存，请检查本机存储后重试。"
		return err
	}
	s.opening = &o
	return nil
}

func (s *Store) persistOpening(id string, o Opening, publish bool, spans []interview.Span) error {
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if publish {
		turn := Turn{Role: "assistant", Text: o.Question, Source: "opening", Spans: spans}
		if _, err := insertTurn(tx, id, turn, time.Now().UnixMilli()); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("UPDATE sessions SET opening=? WHERE id=?", string(raw), id); err != nil {
		return err
	}
	return tx.Commit()
}

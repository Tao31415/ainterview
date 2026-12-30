package storage

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"

	"github.com/Tao31415/ainterview/core/internal/audio"
)

// ReviewMaterials is an ended session without scores. Both export and
// delivery release the snapshot transaction before reading any samples.
type ReviewMaterials struct {
	ID                 string
	StartedAt, EndedAt int64
	Review             *Review
	Messages           []Message
	Missing            []MissingInput
	RecordingDeleted   bool
	audioDir           string
	recordings         map[int64]*AnswerAudio
}

func (s *Store) ReviewMaterials(ctx context.Context, id string) (*ReviewMaterials, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return s.reviewMaterials(tx, id)
}

func (s *Store) reviewMaterials(tx *sql.Tx, id string) (*ReviewMaterials, error) {
	var err error
	m := &ReviewMaterials{ID: id, audioDir: s.audioDir}
	if m.Review, err = loadReview(tx, id); err != nil {
		return nil, err
	}
	if err := tx.QueryRow("SELECT started_at, ended_at, recording_deleted FROM sessions WHERE id=? AND ended_at IS NOT NULL", id).Scan(&m.StartedAt, &m.EndedAt, &m.RecordingDeleted); err != nil {
		return nil, err
	}
	if m.Messages, err = readMessages(tx, id); err != nil {
		return nil, err
	}
	if m.recordings, err = s.recordingIndex(tx, id, 0); err != nil {
		return nil, err
	}
	info, err := readFinalization(tx, id)
	if err != nil {
		return nil, err
	}
	if info != nil {
		m.Missing = info.Missing
	}
	return m, nil
}

type SessionMaterials struct {
	*ReviewMaterials
	Reports     []Score
	ScoreStatus string
}

func (s *Store) ExportMaterials(ctx context.Context, id string) (*SessionMaterials, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	m, err := s.reviewMaterials(tx, id)
	if err != nil {
		return nil, err
	}
	state, reports, err := s.sessionReports(tx, id, false)
	if err != nil {
		return nil, err
	}
	return &SessionMaterials{ReviewMaterials: m, Reports: reports, ScoreStatus: state.Status}, nil
}

var ErrRecordingChanged = errors.New("recording changed during read")

// A range that looks valid in the file index can still have been replaced.
func (m *SessionMaterials) VerifiedRecording(mid int64) (*SampleRange, string) {
	span, status := m.RecordingRange(mid)
	if status != "ready" {
		return nil, status
	}
	stream, err := m.recordings[mid].open(m.audioDir, m.ID)
	if err != nil {
		return nil, "unreadable"
	}
	stream.Close()
	return span, "ready"
}

// RecordingRange describes the index only. CopyPCM must succeed before
// publishing any measurements derived from the samples.
func (m *ReviewMaterials) RecordingRange(mid int64) (*SampleRange, string) {
	a := m.recordings[mid]
	if a == nil {
		return nil, "unlocated"
	}
	return a.SampleRange, a.Status
}

// CopyPCM checks the exact bytes consumed by the caller in one pass.
func (m *ReviewMaterials) CopyPCM(dst io.Writer, mid int64) error {
	a := m.recordings[mid]
	if a == nil || a.Status != "ready" {
		return ErrRecordingChanged
	}
	file, err := os.OpenInRoot(m.audioDir, m.ID+".pcm")
	if err != nil {
		return ErrRecordingChanged
	}
	defer file.Close()
	return a.copyChecked(dst, file)
}

// CopyWAV checks the actual bytes entering a temporary archive. A changed
// file must never silently replace a clip that passed the preview.
func (m *SessionMaterials) CopyWAV(dst io.Writer, mid int64) error {
	a := m.recordings[mid]
	if a == nil || a.Status != "ready" {
		return ErrRecordingChanged
	}
	if _, err := dst.Write(audio.WAVHeader(uint32(a.size()), a.SampleRate)); err != nil {
		return err
	}
	return m.CopyPCM(dst, mid)
}

package storage

import (
	"database/sql"
	"errors"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"

	"github.com/Tao31415/ainterview/core/internal/audio"
)

// Do not backfill positions for pre-upgrade turns. The recorded sample rate
// belongs to each answer, since reconnecting may load a different VAD rate.
const recordingSchema = `
CREATE TABLE IF NOT EXISTS answer_recordings (
 message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
 sample_rate INTEGER NOT NULL,
 start_sample INTEGER NOT NULL,
 end_sample INTEGER NOT NULL,
 checksum INTEGER NOT NULL
);`

func saveRecording(tx *sql.Tx, mid int64, r *audio.Recording) error {
	_, err := tx.Exec(`INSERT INTO answer_recordings
 (message_id,sample_rate,start_sample,end_sample,checksum) VALUES (?,?,?,?,?)`,
		mid, r.SampleRate, r.Start, r.End, r.CRC32)
	return err
}

// AnswerAudio is a live projection, independent of the editable review.
type AnswerAudio struct {
	Status string `json:"status"`
	*SampleRange
	checksum uint32
}

type SampleRange struct {
	SampleRate int   `json:"sample_rate"`
	Start      int64 `json:"start_sample"`
	End        int64 `json:"end_sample"`
}

func (a AnswerAudio) size() int64 { return (a.End - a.Start) * 2 }

func (a AnswerAudio) status(info os.FileInfo, err error) string {
	switch a.SampleRate {
	case 8000, 12000, 16000, 24000, 48000:
	default:
		return "unlocated"
	}
	switch {
	case a.End == -1:
		return "incomplete"
	case errors.Is(err, os.ErrNotExist):
		return "missing"
	case err != nil || !info.Mode().IsRegular():
		return "unreadable"
	case a.Start < 0 || a.End <= a.Start || a.End > info.Size()/2 || a.size() > math.MaxUint32-36:
		return "invalid_range"
	default:
		return "ready"
	}
}

// Restrict both detail and playback to the same ended session and immutable
// voice source. Inspect the file once, without reading samples for the list.
func (s *Store) recordingIndex(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, id string, mid int64) (map[int64]*AnswerAudio, error) {
	if !filepath.IsLocal(id) || filepath.Base(id) != id {
		return nil, sql.ErrNoRows
	}
	query := `SELECT m.id,s.recording_deleted,a.sample_rate,a.start_sample,a.end_sample,a.checksum
 FROM messages m JOIN sessions s ON s.id=m.session_id
 JOIN review_sources r ON r.message_id=m.id
 LEFT JOIN answer_recordings a ON a.message_id=m.id
 WHERE s.id=? AND s.ended_at IS NOT NULL AND m.role='user' AND r.source='voice'`
	args := []any{id}
	if mid != 0 {
		query += " AND m.id=?"
		args = append(args, mid)
	}
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]*AnswerAudio)
	var info os.FileInfo
	var statErr error
	for rows.Next() {
		var message int64
		var deleted bool
		var rate, start, end, checksum sql.NullInt64
		if err := rows.Scan(&message, &deleted, &rate, &start, &end, &checksum); err != nil {
			return nil, err
		}
		if deleted {
			out[message] = &AnswerAudio{Status: "deleted"}
			continue
		}
		if info == nil && statErr == nil {
			info, statErr = os.Lstat(s.AudioPath(id))
		}
		a := &AnswerAudio{SampleRange: &SampleRange{SampleRate: int(rate.Int64), Start: start.Int64, End: end.Int64}, checksum: uint32(checksum.Int64)}
		a.Status = a.status(info, statErr)
		if a.Status != "ready" {
			a.SampleRange = nil
		}
		out[message] = a
	}
	return out, rows.Err()
}

func (s *Store) AnswerRecordings(id string) (map[int64]*AnswerAudio, error) {
	return s.recordingIndex(s.db, id, 0)
}

type AnswerStream struct {
	*io.SectionReader
	file       *os.File
	SampleRate int
}

func (s *AnswerStream) Close() error { return s.file.Close() }

// OpenAnswerAudio checks the selected bytes before streaming them. Never
// expose the full recording, accept caller-supplied offsets or clamp ranges.
func (s *Store) OpenAnswerAudio(id string, mid int64) (*AnswerStream, error) {
	index, err := s.recordingIndex(s.db, id, mid)
	if err != nil {
		return nil, err
	}
	return index[mid].open(s.audioDir, id)
}

func (a *AnswerAudio) open(dir, id string) (*AnswerStream, error) {
	if a == nil || a.Status != "ready" {
		return nil, sql.ErrNoRows
	}
	file, err := os.OpenInRoot(dir, id+".pcm")
	if err != nil {
		return nil, sql.ErrNoRows
	}
	if err := a.copyChecked(io.Discard, file); err != nil {
		file.Close()
		return nil, sql.ErrNoRows
	}
	return &AnswerStream{SectionReader: io.NewSectionReader(file, a.Start*2, a.size()), file: file, SampleRate: a.SampleRate}, nil
}

// Use a disposable destination. On an incomplete read or a checksum mismatch
// the caller must discard the copy, even if all writes succeeded.
func (a *AnswerAudio) copyChecked(dst io.Writer, file *os.File) error {
	sum := crc32.NewIEEE()
	n, err := io.Copy(io.MultiWriter(dst, sum), io.NewSectionReader(file, a.Start*2, a.size()))
	if err != nil {
		return err
	}
	if n != a.size() || sum.Sum32() != a.checksum {
		return ErrRecordingChanged
	}
	return nil
}

package storage

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

type ComparisonVersions struct {
	Source int `json:"source_version"`
	Retake int `json:"retake_version"`
}

// Only pass the immutable report and the requested occurrence to analysis.
// The latest review is not authoritative for past answer assignments.
type ComparisonMaterial struct {
	Report     Score
	Versions   []int
	Asked      Question
	Messages   []Message
	Recordings map[int64]*AnswerAudio
}

type ComparisonPair struct {
	Source, Retake ComparisonMaterial
	OriginVersion  int
}

// RetakeComparison only accepts an existing directed relation. Both reads and
// the optional choice of versions share a snapshot. Never store a score,
// comparison result or transcript in the selection.
func (s *Store) RetakeComparison(ctx context.Context, id, source string, choice *ComparisonVersions) (*ComparisonPair, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var pair ComparisonPair
	var question string
	var versions ComparisonVersions
	err = tx.QueryRowContext(ctx, `SELECT r.question_id,r.report_version,coalesce(c.source_version,r.report_version),coalesce(c.retake_version,1)
 FROM session_retakes r LEFT JOIN retake_comparisons c ON c.session_id=r.session_id
 WHERE r.session_id=? AND r.source_session_id=? AND r.session_id<>r.source_session_id`, id, source).
		Scan(&question, &pair.OriginVersion, &versions.Source, &versions.Retake)
	if err != nil {
		return nil, err
	}
	if choice != nil {
		versions = *choice
	}
	if pair.Source, err = s.comparisonMaterial(tx, source, versions.Source, question); err != nil {
		return nil, err
	}
	if pair.Retake, err = s.comparisonMaterial(tx, id, versions.Retake, ""); err != nil {
		return nil, err
	}
	if choice != nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO retake_comparisons(session_id,source_version,retake_version) VALUES(?,?,?)
 ON CONFLICT(session_id) DO UPDATE SET source_version=excluded.source_version,retake_version=excluded.retake_version`, id, versions.Source, versions.Retake)
		if err != nil {
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
	}
	return &pair, nil
}

func (s *Store) comparisonMaterial(tx *sql.Tx, id string, version int, question string) (ComparisonMaterial, error) {
	var out ComparisonMaterial
	m, err := s.reviewMaterials(tx, id)
	if err != nil {
		return out, err
	}
	out.Messages, out.Recordings = m.Messages, m.recordings
	if question != "" {
		if q := m.Review.question(question); q != nil {
			out.Asked = *q
		}
	} else {
		// A retake always starts with one immutable opening span. Do not accept
		// a newly marked question, even one with the same text.
		opening, err := newReview(tx, id)
		if err != nil {
			return out, err
		}
		if len(opening.Questions) == 1 && len(m.Messages) > 0 && opening.Questions[0].MessageID == m.Messages[0].ID && opening.Questions[0].Text == m.Messages[0].Content {
			out.Asked = opening.Questions[0]
		}
	}
	rows, err := tx.Query("SELECT version FROM scores WHERE session_id=? ORDER BY version DESC", id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return out, err
		}
		out.Versions = append(out.Versions, v)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if len(out.Versions) == 0 {
		return out, ErrNoComparisonReport
	}
	if version < 1 || !slices.Contains(out.Versions, version) {
		return out, sql.ErrNoRows
	}
	selected, err := readSelectedReports(tx, id, false, version)
	if err != nil {
		return out, err
	}
	if len(selected) != 1 {
		return out, sql.ErrNoRows
	}
	out.Report = selected[0]
	return out, nil
}

var ErrNoComparisonReport = errors.New("尚无可选择的评分报告。")

package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
)

// UpgradeCopy operates only on a private, inactive copy. Do not use NewStore
// here: resuming a live session would create its PCM before we could copy it.
// Copy only files owned by surviving sessions, never a directory listing.
func UpgradeCopy(ctx context.Context, path, audioDir string, copyAudio func(string) error) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	invalid := errors.New("inconsistent practice data")
	// Every released schema, including v1, has these four tables. A blank
	// SQLite file or a different application's database is not an empty history.
	const totals = `SELECT (SELECT count(*) FROM sessions), (SELECT count(*) FROM messages),
	    (SELECT count(*) FROM scores), (SELECT count(*) FROM dimension_scores)`
	var before, after [4]int64
	count := func(n *[4]int64) error {
		return db.QueryRowContext(ctx, totals).Scan(&n[0], &n[1], &n[2], &n[3])
	}
	if err := count(&before); err != nil {
		return err
	}
	s := &Store{db: db, audioDir: audioDir}
	if err := s.migrate(); err != nil {
		return err
	}
	if err := count(&after); err != nil || before != after {
		return invalid
	}
	var ok string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
		return invalid
	}
	// Older schemas did not declare every cross-session reference as a
	// foreign key. Check the selected versions as well as the original one.
	var broken bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_foreign_key_check)
	 OR EXISTS (SELECT 1 FROM messages m LEFT JOIN sessions s ON s.id=m.session_id WHERE s.id IS NULL)
	 OR EXISTS (SELECT 1 FROM scores sc LEFT JOIN sessions s ON s.id=sc.session_id WHERE s.id IS NULL)
	 OR EXISTS (SELECT 1 FROM dimension_scores d
	   LEFT JOIN scores sc ON sc.id=d.score_id AND sc.session_id=d.session_id WHERE sc.id IS NULL)
	 OR EXISTS (SELECT 1 FROM session_retakes r
	   LEFT JOIN sessions child ON child.id=r.session_id
	   LEFT JOIN sessions parent ON parent.id=r.source_session_id
	   LEFT JOIN scores original ON original.session_id=r.source_session_id AND original.version=r.report_version
	   WHERE child.id IS NULL OR parent.id IS NULL OR original.id IS NULL)
	 OR EXISTS (SELECT 1 FROM retake_comparisons c
	   JOIN session_retakes r ON r.session_id=c.session_id
	   LEFT JOIN scores a ON a.session_id=r.source_session_id AND a.version=c.source_version
	   LEFT JOIN scores b ON b.session_id=r.session_id AND b.version=c.retake_version
	   WHERE a.id IS NULL OR b.id IS NULL)`).Scan(&broken)
	if err != nil || broken {
		return invalid
	}
	if _, err := s.ListPracticeConfigs(); err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, "SELECT id, ended_at IS NULL, recording_deleted FROM sessions")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var active, deleted bool
		if err := rows.Scan(&id, &active, &deleted); err != nil {
			return err
		}
		if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
			return invalid
		}
		if !deleted {
			if err := copyAudio(id + ".pcm"); err != nil {
				return err
			}
		}
		if active {
			if err := copyAudio(id + ".finalizing.json"); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Exercise the same decoders as history and export while failure can
	// still leave the old profile in service. No model calls or audio writes.
	history, err := s.ListSessions()
	if err != nil {
		return err
	}
	for _, item := range history {
		if _, err := s.ExportMaterials(ctx, item.ID); err != nil {
			return err
		}
		if _, _, err := s.SessionPracticeConfig(item.ID); err != nil {
			return err
		}
	}
	return nil
}

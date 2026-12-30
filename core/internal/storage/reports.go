package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// ReportBasis is the immutable, public part of a successful attempt. Never
// copy a provider URL, route fingerprint, credential or the current practice.
// A nil slice means the original input references were not recorded.
type ReportBasis struct {
	Feedback         *QuestionFeedback `json:"feedback,omitempty"`
	Model            string            `json:"model"`
	Rubric           []ReportCriterion `json:"rubric"`
	AnswerMessageIDs []int64           `json:"answer_message_ids"`
}

type ReportCriterion struct {
	Name     string   `json:"name"`
	Weight   *float64 `json:"weight"`
	Criteria string   `json:"criteria"`
}

// Pre-versioning Core kept only the last score and its dimensions per session.
// Keep those rows and their IDs. Assign versions in insertion order, never by
// timestamp or attempt number. Commit the schema and backfill together.
func (s *Store) migrateReports() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var migrated bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('scores') WHERE name='version')").Scan(&migrated); err != nil {
		return err
	}
	if migrated {
		return nil
	}
	if _, err := tx.Exec(`
 ALTER TABLE scores ADD COLUMN version INTEGER;
 ALTER TABLE scores ADD COLUMN basis TEXT;
 ALTER TABLE dimension_scores ADD COLUMN score_id INTEGER REFERENCES scores(id) ON DELETE CASCADE;
 CREATE INDEX scores_by_session ON scores(session_id,id);
 CREATE INDEX dimensions_by_score ON dimension_scores(score_id,id);
 UPDATE scores AS s SET version=(SELECT COUNT(*) FROM scores WHERE session_id=s.session_id AND id<=s.id);
 CREATE UNIQUE INDEX scores_by_version ON scores(session_id,version);
 UPDATE dimension_scores AS d SET score_id=(SELECT MAX(id) FROM scores WHERE session_id=d.session_id);
 `); err != nil {
		return err
	}
	// Only a successful job is evidence for the surviving result. A later
	// failed, interrupted or in-flight rerun carries different conditions.
	rows, err := tx.Query(`SELECT (SELECT MAX(id) FROM scores WHERE session_id=j.session_id), j.conditions
 FROM scoring_jobs j WHERE j.status=? AND EXISTS (SELECT 1 FROM scores WHERE session_id=j.session_id)`, ScoreSuccess)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		var basis ReportBasis
		if json.Unmarshal([]byte(raw), &basis) != nil {
			continue
		}
		basis.AnswerMessageIDs = nil
		data, err := json.Marshal(basis)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE scores SET basis=? WHERE id=?", string(data), id); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

// saveScore appends one report. The caller has already claimed the attempt
// inside this transaction, so a rejected duplicate cannot consume a version.
func saveScore(tx *sql.Tx, score Score) error {
	if score.CreatedAt.IsZero() {
		score.CreatedAt = time.Now()
	}
	basis, err := json.Marshal(score.Basis)
	if err != nil {
		return err
	}
	var id int64
	err = tx.QueryRow(`INSERT INTO scores(session_id,overall,created_at,version,basis)
 SELECT id,?,?,(SELECT COALESCE(MAX(version),0)+1 FROM scores WHERE session_id=?),?
 FROM sessions WHERE id=? RETURNING id`, score.Overall, score.CreatedAt.UnixMilli(), score.SessionID, string(basis), score.SessionID).Scan(&id)
	if err != nil {
		return fmt.Errorf("append score: %w", err)
	}
	for _, d := range score.Dimensions {
		if _, err := tx.Exec("INSERT INTO dimension_scores(score_id,session_id,name,score) VALUES(?,?,?,?)", id, score.SessionID, d.Name, d.Score); err != nil {
			return fmt.Errorf("append dimension: %w", err)
		}
	}
	return nil
}

// Load each snapshot once even when it has many dimensions. Both queries
// share the same transaction and pair rows by immutable score ID.
func readReports(tx *sql.Tx, sessionID string, latestOnly bool) ([]Score, error) {
	return readSelectedReports(tx, sessionID, latestOnly, 0)
}

// A comparison reads just the two requested snapshots, even with long histories.
func readSelectedReports(tx *sql.Tx, sessionID string, latestOnly bool, version int) ([]Score, error) {
	selection := " FROM scores WHERE session_id=? ORDER BY version DESC"
	args := []any{sessionID}
	if version > 0 {
		selection = " FROM scores WHERE session_id=? AND version=?"
		args = append(args, version)
	} else if latestOnly {
		selection += " LIMIT 1"
	}
	rows, err := tx.Query("SELECT id,version,overall,created_at,basis"+selection, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reports := []Score{}
	index := make(map[int64]int)
	for rows.Next() {
		var id, created int64
		var basis sql.NullString
		sc := Score{SessionID: sessionID}
		if err := rows.Scan(&id, &sc.Version, &sc.Overall, &created, &basis); err != nil {
			return nil, err
		}
		sc.CreatedAt = time.UnixMilli(created)
		if basis.Valid {
			if err := json.Unmarshal([]byte(basis.String), &sc.Basis); err != nil {
				return nil, err
			}
		}
		index[id] = len(reports)
		reports = append(reports, sc)
	}
	if err := rows.Err(); err != nil || len(reports) == 0 {
		return reports, err
	}
	dims, err := tx.Query("SELECT score_id,name,score FROM dimension_scores WHERE session_id=? AND score_id IN (SELECT id"+selection+") ORDER BY score_id,id", append([]any{sessionID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer dims.Close()
	for dims.Next() {
		var id int64
		var d DimensionScore
		if err := dims.Scan(&id, &d.Name, &d.Score); err != nil {
			return nil, err
		}
		i, ok := index[id]
		if !ok {
			return nil, fmt.Errorf("missing parent score for dimension")
		}
		report := &reports[i]
		report.Dimensions = append(report.Dimensions, d)
	}
	return reports, dims.Err()
}

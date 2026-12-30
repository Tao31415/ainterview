package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Message is a persisted conversation turn.
type Message struct {
	ID        int64
	Role      string
	Content   string
	CreatedAt time.Time
}

// SessionSummary describes an ended session and its latest score.
type SessionSummary struct {
	ScoreState
	ID        string
	StartedAt time.Time
	EndedAt   time.Time
	Overall   float64
	Scored    bool
	Practice  *PracticeConfig
}

// DimensionScore is a per-dimension score.
type DimensionScore struct {
	Name  string
	Score float64
}

// Score is the persisted scoring result for a session.
type Score struct {
	SessionID  string
	Overall    float64
	Dimensions []DimensionScore
	CreatedAt  time.Time
}

// Store persists session text/metadata in SQLite and audio in files, with
// real-time append (ADR 0003).
type Store struct {
	failedWrites sync.Map // session ID -> failed ScoreState not yet writable
	// Only one file cleanup may own a session ID at a time.
	cleanupMu sync.Mutex
	// Serialize shutdown with recording and finalization so a late ASR result
	// cannot replace a new process's checkpoint after this store closes.
	finalizeMu   sync.Mutex
	closed       bool
	db           *sql.DB
	audioDir     string
	sessionID    string
	playbackMode string
	practice     *PracticeConfig
	opening      *Opening
	audioFile    *os.File
	interrupted  *Checkpoint
	gaps         []MissingInput
}

// NewStore opens (or creates) the SQLite database and audio directory.
func NewStore(dbPath, audioDir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite has one writer. Queue local operations on one connection so a
	// background score cannot contend with the next session's writes.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		return nil, fmt.Errorf("create audio dir: %w", err)
	}
	s := &Store{db: db, audioDir: audioDir}
	if err := s.migrate(); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.resumeOpenSession(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database and any open audio file.
func (s *Store) Close() error {
	s.finalizeMu.Lock()
	defer s.finalizeMu.Unlock()
	s.closed = true
	if s.audioFile != nil {
		s.audioFile.Close()
		s.audioFile = nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	started_at INTEGER,
	ended_at INTEGER,
	practice_config_id TEXT,
	practice_config TEXT,
 opening TEXT
);
CREATE TABLE IF NOT EXISTS practice_configs (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	persona TEXT NOT NULL,
	rubric TEXT NOT NULL,
	question_bank TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS finalizations (
	session_id TEXT PRIMARY KEY,
	progress TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS scoring_jobs (
    session_id TEXT PRIMARY KEY,
    status TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    failure TEXT NOT NULL DEFAULT '',
    conditions TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT,
	role TEXT,
	content TEXT,
	created_at INTEGER
);
CREATE TABLE IF NOT EXISTS scores (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT,
	overall REAL,
	created_at INTEGER
);
CREATE TABLE IF NOT EXISTS dimension_scores (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT,
	name TEXT,
	score REAL
);`
	if _, err := s.db.Exec(schema + reviewSchema + recordingSchema + cleanupSchema); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// Older databases already have sessions, so add the snapshot columns
	// individually instead of relying on CREATE TABLE IF NOT EXISTS.
	for _, column := range []string{"practice_config_id TEXT", "practice_config TEXT", "opening TEXT", "playback_mode TEXT NOT NULL DEFAULT 'whole'", "reply_notice TEXT", "recording_deleted INTEGER NOT NULL DEFAULT 0"} {
		name := column[:strings.IndexByte(column, ' ')]
		var present int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name=?`, name).Scan(&present); err != nil {
			return fmt.Errorf("inspect session schema: %w", err)
		}
		if present == 0 {
			if _, err := s.db.Exec("ALTER TABLE sessions ADD COLUMN " + column); err != nil {
				return fmt.Errorf("add session column %s: %w", name, err)
			}
		}
	}
	// A new process cannot finish an old provider call. Do not bill it again.
	if _, err := s.db.Exec("UPDATE scoring_jobs SET status=?, failure=? WHERE status=?", ScoreFailed, "Core 重启中断了评分，请重试。", ScoreRunning); err != nil {
		return fmt.Errorf("recover scoring: %w", err)
	}
	return nil
}

// resumeOpenSession reattaches to the most recent unfinished session after a
// Core restart, reopening its audio file for append.
func (s *Store) resumeOpenSession() error {
	var id string
	err := s.db.QueryRow(
		`SELECT id, playback_mode FROM sessions WHERE ended_at IS NULL ORDER BY started_at DESC LIMIT 1`,
	).Scan(&id, &s.playbackMode)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("query open session: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(s.audioDir, id+".pcm"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("reopen audio file: %w", err)
	}
	s.sessionID = id
	s.audioFile = f
	s.practice, _, err = s.SessionPracticeConfig(id)
	if err != nil {
		return err
	}
	if err := s.restoreOpening(id); err != nil {
		return err
	}
	if err := s.loadCheckpoint(id); err != nil {
		return err
	}
	info, err := s.Finalization(id)
	if err != nil {
		return err
	}
	if s.interrupted != nil {
		info = &s.interrupted.Finalization
	}
	if info != nil {
		for _, gap := range info.Missing {
			if gap.BeforeEnd {
				s.gaps = append(s.gaps, gap)
			}
		}
	}
	return nil
}

// StartSession creates a new session record and opens its audio file, returning
// the session ID.
func (s *Store) StartSession() (string, error) {
	return s.StartSessionWithPracticeConfig(PracticeConfig{})
}

// StartSessionWithPracticeConfig snapshots the selected practice at the
// boundary. Later edits therefore cannot change an active or historical
// session's prompt or scoring rubric.
func (s *Store) StartSessionWithPracticeConfig(p PracticeConfig) (string, error) {
	return s.StartPractice(p, "", "whole")
}

// StartPractice snapshots the playback policy in the same insert as the
// practice and opening. Sessions predating this policy always use whole.
func (s *Store) StartPractice(p PracticeConfig, mode, playback string) (string, error) {
	s.finalizeMu.Lock()
	defer s.finalizeMu.Unlock()
	if s.closed {
		return "", fmt.Errorf("store closed")
	}
	if playback != "sentence" && playback != "whole" {
		return "", fmt.Errorf("invalid playback mode")
	}
	var opening *Opening
	if mode != "" {
		opening = &Opening{Text: "pending", Audio: "skipped", Attempt: 1}
		if mode == "voice" {
			opening.Audio = "idle"
		}
	}
	var state any
	if opening != nil {
		b, err := json.Marshal(opening)
		if err != nil {
			return "", err
		}
		state = string(b)
	}
	id := fmt.Sprintf("%d", time.Now().UnixNano())
	var practice *PracticeConfig
	var practiceID, snapshot any
	if p.ID != "" {
		practice = p.clone()
		raw, err := json.Marshal(practice)
		if err != nil {
			return "", fmt.Errorf("snapshot practice config: %w", err)
		}
		practiceID, snapshot = p.ID, string(raw)
	}
	// A session row is also a recovery marker. Do not commit one until
	// the recording can be opened, or a failed start will revive on restart.
	path := s.AudioPath(id)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", fmt.Errorf("open audio file: %w", err)
	}
	if _, err := s.db.Exec(
		`INSERT INTO sessions (id, started_at, practice_config_id, practice_config, opening, playback_mode) VALUES (?, ?, ?, ?, ?, ?)`,
		id, time.Now().UnixMilli(), practiceID, snapshot, state, playback,
	); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("start session: %w", err)
	}
	s.sessionID, s.audioFile, s.practice, s.opening = id, f, practice, opening
	s.playbackMode = playback
	return id, nil
}

// EndSession marks the current session ended and closes its audio file.
func (s *Store) EndSession() error {
	s.finalizeMu.Lock()
	defer s.finalizeMu.Unlock()
	if s.sessionID == "" {
		return nil
	}
	if _, err := s.db.Exec(
		`UPDATE sessions SET ended_at = ? WHERE id = ?`,
		time.Now().UnixMilli(), s.sessionID,
	); err != nil {
		return fmt.Errorf("end session: %w", err)
	}
	s.clearSession()
	return nil
}

func (s *Store) clearSession() {
	if s.audioFile != nil {
		s.audioFile.Close()
		s.audioFile = nil
	}
	s.playbackMode = ""
	s.practice = nil
	s.opening = nil
	s.interrupted = nil
	s.gaps = nil
	s.sessionID = ""
}

func (s *Store) ActivePlaybackMode() string { return s.playbackMode }

// PlaybackMode reads the policy even after the session has ended.
func (s *Store) PlaybackMode(id string) (string, error) {
	var mode string
	err := s.db.QueryRow("SELECT playback_mode FROM sessions WHERE id=?", id).Scan(&mode)
	return mode, err
}

// SaveReplyNotice persists only an interruption reason and any incomplete
// text. A restarted process never has an actionable resume index or audio job.
func (s *Store) SaveReplyNotice(id, notice string) error {
	_, err := s.db.Exec("UPDATE sessions SET reply_notice=NULLIF(?1, '') WHERE id=?2 AND reply_notice IS NOT NULLIF(?1, '')", notice, id)
	return err
}

func (s *Store) ReplyNotice(id string) (string, error) {
	var notice sql.NullString
	err := s.db.QueryRow("SELECT reply_notice FROM sessions WHERE id=?", id).Scan(&notice)
	return notice.String, err
}

// SessionID returns the ID of the active session, or "" if none.
func (s *Store) SessionID() string {
	return s.sessionID
}

// SessionPracticeConfig returns the immutable practice snapshot captured when
// a session started. A false result means this is a legacy session whose
// practice conditions cannot be verified.
func (s *Store) SessionPracticeConfig(sessionID string) (*PracticeConfig, bool, error) {
	var raw sql.NullString
	if err := s.db.QueryRow(`SELECT practice_config FROM sessions WHERE id=?`, sessionID).Scan(&raw); err != nil {
		if err == sql.ErrNoRows {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("query session practice config: %w", err)
	}
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return nil, false, nil
	}
	var p PracticeConfig
	if err := json.Unmarshal([]byte(raw.String), &p); err != nil {
		return nil, false, fmt.Errorf("decode session practice config: %w", err)
	}
	return &p, true, nil
}

// AudioPath returns the audio file path for a session.
func (s *Store) AudioPath(sessionID string) string {
	return filepath.Join(s.audioDir, sessionID+".pcm")
}

// SaveMessage persists a conversation turn in real time.
func (s *Store) SaveMessage(role, content string) error {
	if s.sessionID == "" {
		return fmt.Errorf("no active session")
	}
	_, err := s.db.Exec(
		`INSERT INTO messages (session_id, role, content, created_at) VALUES (?, ?, ?, ?)`,
		s.sessionID, role, content, time.Now().UnixMilli(),
	)
	if err != nil {
		return fmt.Errorf("save message: %w", err)
	}
	return nil
}

// AppendAudio returns the first sample actually written. Inspect the open
// file after the append so reconnects and process restarts need no counters.
func (s *Store) AppendAudio(data []byte) (int64, error) {
	s.finalizeMu.Lock()
	defer s.finalizeMu.Unlock()
	if s.audioFile == nil || len(data)%2 != 0 {
		return -1, fmt.Errorf("cannot append PCM frame")
	}
	n, err := s.audioFile.Write(data)
	if err != nil {
		return -1, fmt.Errorf("append audio: %w", err)
	}
	info, err := s.audioFile.Stat()
	if err != nil {
		return -1, fmt.Errorf("stat audio: %w", err)
	}
	start := info.Size() - int64(n)
	if start < 0 || start%2 != 0 || n != len(data) {
		return -1, fmt.Errorf("invalid audio frame position")
	}
	return start / 2, nil
}

// Messages returns the persisted messages for a session, in order.
func (s *Store) Messages(sessionID string) ([]Message, error) {
	return readMessages(s.db, sessionID)
}

func readMessages(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, sessionID string) ([]Message, error) {
	rows, err := q.Query(
		`SELECT id, role, content, created_at FROM messages WHERE session_id = ? ORDER BY id`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("query messages: %w", err)
	}
	defer rows.Close()

	var out []Message
	for rows.Next() {
		var m Message
		var created int64
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = time.UnixMilli(created)
		out = append(out, m)
	}
	return out, rows.Err()
}

// SaveScore persists a scoring result for a session.
func (s *Store) SaveScore(score Score) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("save score: %w", err)
	}
	defer tx.Rollback()
	if err := saveScore(tx, score); err != nil {
		return err
	}
	return tx.Commit()
}

func saveScore(tx *sql.Tx, score Score) error {
	var exists int
	if err := tx.QueryRow("SELECT 1 FROM sessions WHERE id=?", score.SessionID).Scan(&exists); err != nil {
		return err
	}
	if score.CreatedAt.IsZero() {
		score.CreatedAt = time.Now()
	}
	if _, err := tx.Exec(
		`DELETE FROM dimension_scores WHERE session_id = ?`,
		score.SessionID,
	); err != nil {
		return fmt.Errorf("clear old dimension scores: %w", err)
	}
	if _, err := tx.Exec(
		`DELETE FROM scores WHERE session_id = ?`,
		score.SessionID,
	); err != nil {
		return fmt.Errorf("clear old score: %w", err)
	}

	if _, err := tx.Exec(
		`INSERT INTO scores (session_id, overall, created_at) VALUES (?, ?, ?)`,
		score.SessionID, score.Overall, score.CreatedAt.UnixMilli(),
	); err != nil {
		return fmt.Errorf("save score: %w", err)
	}
	for _, d := range score.Dimensions {
		if _, err := tx.Exec(
			`INSERT INTO dimension_scores (session_id, name, score) VALUES (?, ?, ?)`,
			score.SessionID, d.Name, d.Score,
		); err != nil {
			return fmt.Errorf("save dimension score: %w", err)
		}
	}
	return nil
}

// readScore reads both the total and its dimensions from the same snapshot.
func readScore(tx *sql.Tx, sessionID string) (Score, error) {
	var sc Score
	var created int64
	err := tx.QueryRow(
		`SELECT overall, created_at FROM scores WHERE session_id = ? ORDER BY id DESC LIMIT 1`,
		sessionID,
	).Scan(&sc.Overall, &created)
	if err == sql.ErrNoRows {
		return Score{}, nil
	}
	if err != nil {
		return Score{}, fmt.Errorf("query score: %w", err)
	}
	sc.SessionID = sessionID
	sc.CreatedAt = time.UnixMilli(created)

	rows, err := tx.Query(
		`SELECT name, score FROM dimension_scores WHERE session_id = ? ORDER BY id`,
		sessionID,
	)
	if err != nil {
		return Score{}, fmt.Errorf("query dimension scores: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d DimensionScore
		if err := rows.Scan(&d.Name, &d.Score); err != nil {
			return Score{}, err
		}
		sc.Dimensions = append(sc.Dimensions, d)
	}
	return sc, rows.Err()
}

// LatestScore returns the most recently saved score across all sessions, or a
// zero Score when nothing has been scored yet.
func (s *Store) LatestScore() (Score, error) {
	var sessionID string
	err := s.db.QueryRow(
		`SELECT session_id FROM scores ORDER BY id DESC LIMIT 1`,
	).Scan(&sessionID)
	if err == sql.ErrNoRows {
		return Score{}, nil
	}
	if err != nil {
		return Score{}, fmt.Errorf("query latest score: %w", err)
	}
	return s.Score(sessionID)
}

// LatestEndedSessionID returns the ID of the most recently ended session, or
// "" when no session has ended yet.
func (s *Store) LatestEndedSessionID() (string, error) {
	var id string
	err := s.db.QueryRow(
		`SELECT id FROM sessions WHERE ended_at IS NOT NULL ORDER BY ended_at DESC, rowid DESC LIMIT 1`,
	).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("query latest ended session: %w", err)
	}
	return id, nil
}

// ListSessions returns ended sessions ordered most-recently-ended first, each
// paired with its latest score when present.
func (s *Store) ListSessions() ([]SessionSummary, error) {
	rows, err := s.db.Query(`
		SELECT s.id, s.started_at, s.ended_at, s.practice_config, sc.overall,
			COALESCE(j.status,''), COALESCE(j.attempt,0), COALESCE(j.failure,'')
		FROM sessions s
		LEFT JOIN scoring_jobs j ON j.session_id = s.id
		LEFT JOIN scores sc ON sc.id = (
			SELECT id FROM scores WHERE session_id = s.id ORDER BY id DESC LIMIT 1
		)
		WHERE s.ended_at IS NOT NULL
		ORDER BY s.ended_at DESC, s.rowid DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("query sessions: %w", err)
	}
	defer rows.Close()
	out := []SessionSummary{}
	for rows.Next() {
		var item SessionSummary
		var started, ended int64
		var practice sql.NullString
		var overall sql.NullFloat64
		if err := rows.Scan(&item.ID, &started, &ended, &practice, &overall, &item.Status, &item.Attempt, &item.Error); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		item.StartedAt = time.UnixMilli(started)
		item.EndedAt = time.UnixMilli(ended)
		if practice.Valid && strings.TrimSpace(practice.String) != "" {
			var snapshot PracticeConfig
			if err := json.Unmarshal([]byte(practice.String), &snapshot); err == nil {
				item.Practice = &snapshot
			}
		}
		if overall.Valid {
			item.Scored = true
			if item.Status == "" {
				item.Status = ScoreSuccess
			}
			item.Overall = overall.Float64
		}
		item.ScoreState = s.visibleState(item.ID, item.ScoreState)
		out = append(out, item)
	}
	return out, rows.Err()
}

// SessionExists reports whether a session with the given ID exists.
func (s *Store) SessionExists(id string) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM sessions WHERE id = ? LIMIT 1`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query session: %w", err)
	}
	return true, nil
}

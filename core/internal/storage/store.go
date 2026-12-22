package storage

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Message is a persisted conversation turn.
type Message struct {
	Role      string
	Content   string
	CreatedAt time.Time
}

// Store persists session text/metadata in SQLite and audio in files, with
// real-time append (ADR 0003).
type Store struct {
	db        *sql.DB
	audioDir  string
	sessionID string
	audioFile *os.File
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
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		return nil, fmt.Errorf("create audio dir: %w", err)
	}
	s := &Store{db: db, audioDir: audioDir}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

// Close closes the database and any open audio file.
func (s *Store) Close() error {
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
	ended_at INTEGER
);
CREATE TABLE IF NOT EXISTS messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT,
	role TEXT,
	content TEXT,
	created_at INTEGER
);`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

// StartSession creates a new session record and opens its audio file, returning
// the session ID.
func (s *Store) StartSession() (string, error) {
	id := fmt.Sprintf("%d", time.Now().UnixNano())
	if _, err := s.db.Exec(
		`INSERT INTO sessions (id, started_at) VALUES (?, ?)`,
		id, time.Now().UnixMilli(),
	); err != nil {
		return "", fmt.Errorf("start session: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(s.audioDir, id+".pcm"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", fmt.Errorf("open audio file: %w", err)
	}
	s.sessionID = id
	s.audioFile = f
	return id, nil
}

// EndSession marks the current session ended and closes its audio file.
func (s *Store) EndSession() error {
	if s.sessionID == "" {
		return nil
	}
	if _, err := s.db.Exec(
		`UPDATE sessions SET ended_at = ? WHERE id = ?`,
		time.Now().UnixMilli(), s.sessionID,
	); err != nil {
		return fmt.Errorf("end session: %w", err)
	}
	if s.audioFile != nil {
		s.audioFile.Close()
		s.audioFile = nil
	}
	s.sessionID = ""
	return nil
}

// SessionID returns the ID of the active session, or "" if none.
func (s *Store) SessionID() string {
	return s.sessionID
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

// AppendAudio appends an uplink audio chunk to the session audio file in real
// time.
func (s *Store) AppendAudio(data []byte) error {
	if s.audioFile == nil {
		return nil
	}
	if _, err := s.audioFile.Write(data); err != nil {
		return fmt.Errorf("append audio: %w", err)
	}
	return nil
}

// Messages returns the persisted messages for a session, in order.
func (s *Store) Messages(sessionID string) ([]Message, error) {
	rows, err := s.db.Query(
		`SELECT role, content, created_at FROM messages WHERE session_id = ? ORDER BY id`,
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
		if err := rows.Scan(&m.Role, &m.Content, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = time.UnixMilli(created)
		out = append(out, m)
	}
	return out, rows.Err()
}
